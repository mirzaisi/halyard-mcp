package daemon

import (
	"bufio"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"halyard/internal/archive"
	"halyard/internal/config"
	"halyard/internal/policy"
)

// readableChats returns every JID of every chat the read policy allows, with
// LID and phone forms grouped the same way the reader groups them.
func (d *Daemon) readableChats(ctx context.Context, cfg *config.Config) map[string]bool {
	out := map[string]bool{}
	rules, ok := d.storeRules(ctx)
	if !ok {
		return out
	}
	lidToPN, pnToLID := map[string]string{}, map[string][]string{}
	if rows, err := d.DB.QueryContext(ctx, `SELECT lid, pn FROM jid_links`); err == nil {
		for rows.Next() {
			var l, p string
			if rows.Scan(&l, &p) == nil {
				lidToPN[l] = p
				pnToLID[p] = append(pnToLID[p], l)
			}
		}
		rows.Close()
	}
	groups := map[string]*policy.Chat{}
	rows, err := d.DB.QueryContext(ctx, `SELECT jid, is_group FROM chats`)
	if err != nil {
		return out
	}
	for rows.Next() {
		var j string
		var g int
		if rows.Scan(&j, &g) != nil {
			continue
		}
		canon := j
		if p, ok := lidToPN[j]; ok {
			canon = p
		}
		c := groups[canon]
		if c == nil {
			c = &policy.Chat{JIDs: append([]string{canon}, pnToLID[canon]...), IsGroup: g == 1 || strings.HasSuffix(canon, "@g.us")}
			groups[canon] = c
		}
		if j != canon && !contains(c.JIDs, j) {
			c.JIDs = append(c.JIDs, j)
		}
	}
	rows.Close()
	for _, c := range groups {
		if policy.CanRead(rules, *c) {
			for _, j := range c.JIDs {
				out[j] = true
			}
		}
	}
	return out
}

func contains(s []string, x string) bool {
	for _, v := range s {
		if v == x {
			return true
		}
	}
	return false
}

// Models the transcriber may load. They must already be on disk: the
// script runs with --local-only and never downloads.
var transcribeModels = map[string]bool{"tiny": true, "base": true, "small": true, "medium": true, "large-v3": true, "large-v3-turbo": true}

// transcribeWorker turns downloaded voice messages of readable chats into
// text with the local faster-whisper add-on (<home>/bin/transcribe.py). The
// audio is decrypted into a private temporary folder for the run and removed
// afterwards; the text is stored in the encrypted archive. Nothing leaves
// this computer.
func (r *runner) transcribeWorker(ctx context.Context) {
	select {
	case <-ctx.Done():
		return
	case <-time.After(2 * time.Minute):
	}
	t := time.NewTicker(5 * time.Minute)
	defer t.Stop()
	for {
		r.transcribeBatch(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// pythonCommand is fixed, never taken from the config: editing the config
// must not be able to start an arbitrary program.
func pythonCommand(script, model string) (string, []string) {
	return pythonExe, append(append([]string{}, pythonArgs...), script, "--model", model, "--local-only")
}

func (r *runner) transcribeBatch(ctx context.Context) {
	cfg, _ := r.d.Cfg.Get()
	if cfg == nil || !cfg.Transcribe.Enabled || !transcribeModels[cfg.Transcribe.Model] {
		return
	}
	script := filepath.Join(r.d.P.Bin, "transcribe.py")
	if _, err := os.Stat(script); err != nil {
		return
	}
	allowed := r.d.readableChats(ctx, cfg)
	if len(allowed) == 0 {
		return
	}
	var args []any
	for j := range allowed {
		args = append(args, j)
	}
	rows, err := r.d.DB.QueryContext(ctx, `SELECT md.chat_jid, md.msg_id, md.path FROM media md
		JOIN messages m ON m.chat_jid = md.chat_jid AND m.msg_id = md.msg_id
		WHERE m.kind IN ('voice','audio','voice_viewonce','audio_viewonce') AND m.chat_jid IN (`+archive.Placeholders(len(args))+`)
		AND NOT EXISTS (SELECT 1 FROM transcripts t WHERE t.chat_jid = md.chat_jid AND t.msg_id = md.msg_id)
		AND NOT EXISTS (SELECT 1 FROM transcript_failures f WHERE f.chat_jid = md.chat_jid AND f.msg_id = md.msg_id AND f.at > ?)
		ORDER BY m.ts DESC, m.rid DESC LIMIT 100`, append(args, time.Now().Add(-24*time.Hour).Unix())...)
	if err != nil {
		return
	}
	type item struct{ chat, id, src, tmp string }
	var items []item
	for rows.Next() {
		var it item
		if rows.Scan(&it.chat, &it.id, &it.src) == nil {
			items = append(items, it)
		}
	}
	rows.Close()
	if len(items) == 0 {
		return
	}
	// decrypt into a fresh private folder, removed when the run ends
	dir, err := os.MkdirTemp(r.d.P.Tmp, "transcribe-")
	if err != nil {
		return
	}
	defer os.RemoveAll(dir)
	byTmp := map[string]*item{}
	var list []string
	for i := range items {
		b, err := r.d.Files.Read(items[i].src)
		if err != nil {
			continue
		}
		items[i].tmp = filepath.Join(dir, fmt.Sprintf("%d.ogg", i))
		if os.WriteFile(items[i].tmp, b, 0o600) != nil {
			continue
		}
		byTmp[items[i].tmp] = &items[i]
		list = append(list, items[i].tmp)
	}
	if len(list) == 0 {
		return
	}

	py, pyArgs := pythonCommand(script, cfg.Transcribe.Model)
	cctx, cancel := context.WithTimeout(ctx, 45*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(cctx, py, pyArgs...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "HF_HUB_OFFLINE=1", "HF_HUB_DISABLE_TELEMETRY=1")
	cmd.Stdin = strings.NewReader(strings.Join(list, "\n"))
	hideWindow(cmd)
	out, err := cmd.StdoutPipe()
	if err != nil {
		return
	}
	var errTail tailBuf
	cmd.Stderr = &errTail
	if err := cmd.Start(); err != nil {
		r.d.Log.Warnf("transcribe: cannot start %s: %v", py, err)
		_ = setMetaBG(r, "transcribe_error", err.Error())
		return
	}
	ok, failed, current := 0, 0, ""
	sc := bufio.NewScanner(out)
	for sc.Scan() {
		line := sc.Text()
		switch {
		case strings.HasPrefix(line, "start "):
			current = strings.TrimPrefix(line, "start ")
		case strings.HasPrefix(line, "ok "):
			if it := byTmp[strings.TrimPrefix(line, "ok ")]; it != nil && r.storeTranscript(it.chat, it.id, it.tmp+".transcript.json", cfg.Transcribe.Model) {
				ok++
			}
			current = ""
		case strings.HasPrefix(line, "err "):
			rest := strings.TrimPrefix(line, "err ")
			for tmp, it := range byTmp {
				if strings.HasPrefix(rest, tmp) {
					r.transcriptFailed(it.chat, it.id, strings.TrimSpace(strings.TrimPrefix(rest, tmp)))
				}
			}
			failed++
			current = ""
		case strings.HasPrefix(line, "fatal "):
			r.d.Log.Warnf("transcribe: %s", line)
			_ = setMetaBG(r, "transcribe_error", strings.TrimPrefix(line, "fatal "))
		case strings.HasPrefix(line, "model "), strings.HasPrefix(line, "warn "):
			r.d.Log.Infof("transcribe: %s", line)
		}
	}
	err = cmd.Wait()
	if err != nil && current != "" {
		// the file being processed crashed or hung the transcriber: skip it for a day
		reason := "crashed: " + err.Error()
		if cctx.Err() == context.DeadlineExceeded {
			reason = "timeout"
		}
		if it := byTmp[current]; it != nil {
			r.transcriptFailed(it.chat, it.id, reason)
		}
	}
	r.d.Log.Infof("transcribe: %d voice messages converted, %d failed (of %d)", ok, failed, len(list))
	if err != nil && ok == 0 {
		msg := err.Error()
		if s := strings.TrimSpace(errTail.String()); s != "" {
			if i := strings.LastIndex(s, "\n"); i >= 0 {
				s = s[i+1:]
			}
			msg += ": " + s
		}
		r.d.Log.Warnf("transcribe: %s", msg)
		_ = setMetaBG(r, "transcribe_error", msg)
	} else {
		_ = setMetaBG(r, "transcribe_error", "")
	}
}

func (r *runner) storeTranscript(chat, id, jsonPath, model string) bool {
	b, err := os.ReadFile(jsonPath)
	if err != nil {
		return false
	}
	var tr struct {
		Text     string `json:"text"`
		Language string `json:"language"`
	}
	if json.Unmarshal(b, &tr) != nil {
		return false
	}
	err = r.d.withTx(context.Background(), func(tx *sql.Tx) error {
		return archive.InsertTranscript(context.Background(), tx, chat, id, strings.TrimSpace(tr.Text), tr.Language, model)
	})
	return err == nil
}

func (r *runner) transcriptFailed(chat, id, why string) {
	_, _ = r.d.DB.ExecContext(context.Background(), `INSERT INTO transcript_failures (chat_jid, msg_id, error, at) VALUES (?,?,?,?)`,
		chat, id, why, time.Now().Unix())
}

func setMetaBG(r *runner, k, v string) error {
	return archive.SetMeta(context.Background(), r.d.DB, k, v)
}

// tailBuf keeps the last 4 KB written to it (python's stderr).
type tailBuf struct {
	mu sync.Mutex
	b  []byte
}

func (t *tailBuf) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.b = append(t.b, p...)
	if len(t.b) > 4096 {
		t.b = t.b[len(t.b)-4096:]
	}
	return len(p), nil
}

func (t *tailBuf) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return string(t.b)
}

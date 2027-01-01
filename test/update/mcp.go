//go:build windows

package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
)

// MCP is a session with a halyard-mcp process over stdio, as an AI app
// holds one: newline-delimited JSON-RPC.
type MCP struct {
	cmd    *exec.Cmd
	in     io.WriteCloser
	mu     sync.Mutex
	next   int
	wait   map[int]chan json.RawMessage
	done   chan struct{}
	Tools  []string
	run    *Run
	stderr *os.File
}

// StartMCP starts the home's halyard-mcp.exe (or the program exe, for a
// helper kept from before an update) and initializes a session as client.
func (h *Home) StartMCP(exe, client, version string) (*MCP, error) {
	if err := h.check(); err != nil {
		return nil, err
	}
	if exe == "" {
		exe = filepath.Join(h.Dir, "bin", "halyard-mcp.exe")
	}
	if err := checkStub(filepath.Dir(exe)); err != nil {
		return nil, err
	}
	lf, err := os.OpenFile(filepath.Join(scratch, "logs", fmt.Sprintf("mcp-%s.log", time.Now().Format("150405.000"))), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(exe)
	cmd.Dir = filepath.Join(h.Dir, "bin")
	cmd.Env = h.Env()
	cmd.Stderr = lf
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	m := &MCP{cmd: cmd, in: in, wait: map[int]chan json.RawMessage{}, done: make(chan struct{}), stderr: lf}
	r := &Run{Name: "halyard-mcp.exe", Cmd: cmd, done: make(chan struct{}), log: lf}
	m.run = r
	runsMu.Lock()
	runs[cmd.Process.Pid] = r
	runsMu.Unlock()
	go func() {
		sc := bufio.NewScanner(out)
		sc.Buffer(make([]byte, 1<<20), 64<<20)
		for sc.Scan() {
			var msg struct {
				ID     *int            `json:"id"`
				Result json.RawMessage `json:"result"`
				Error  json.RawMessage `json:"error"`
				Method string          `json:"method"`
			}
			if json.Unmarshal(sc.Bytes(), &msg) != nil || msg.ID == nil || msg.Method != "" {
				continue // a notification or a request of the server: not needed here
			}
			m.mu.Lock()
			ch := m.wait[*msg.ID]
			delete(m.wait, *msg.ID)
			m.mu.Unlock()
			if ch != nil {
				if len(msg.Error) > 0 {
					ch <- json.RawMessage(`{"_error":` + string(msg.Error) + `}`)
				} else {
					ch <- msg.Result
				}
			}
		}
		close(m.done)
	}()
	go func() {
		_ = cmd.Wait()
		r.code = cmd.ProcessState.ExitCode()
		lf.Close()
		runsMu.Lock()
		delete(runs, cmd.Process.Pid)
		runsMu.Unlock()
		close(r.done)
	}()
	var init json.RawMessage
	if err := m.request("initialize", map[string]any{
		"protocolVersion": "2025-06-18",
		"capabilities":    map[string]any{},
		"clientInfo":      map[string]any{"name": client, "version": version},
	}, &init); err != nil {
		m.Close()
		return nil, err
	}
	m.notify("notifications/initialized")
	var list struct {
		Tools []struct {
			Name string `json:"name"`
		} `json:"tools"`
	}
	if err := m.request("tools/list", map[string]any{}, &list); err != nil {
		m.Close()
		return nil, err
	}
	for _, t := range list.Tools {
		m.Tools = append(m.Tools, t.Name)
	}
	return m, nil
}

func (m *MCP) send(v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	_, err = m.in.Write(append(b, '\n'))
	return err
}

func (m *MCP) notify(method string) { _ = m.send(map[string]any{"jsonrpc": "2.0", "method": method}) }

func (m *MCP) request(method string, params any, out any) error {
	m.mu.Lock()
	m.next++
	id := m.next
	ch := make(chan json.RawMessage, 1)
	m.wait[id] = ch
	m.mu.Unlock()
	if err := m.send(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params}); err != nil {
		return err
	}
	select {
	case res := <-ch:
		if strings.HasPrefix(string(res), `{"_error":`) {
			return fmt.Errorf("%s: %s", method, res)
		}
		if out != nil {
			return json.Unmarshal(res, out)
		}
		return nil
	case <-m.done:
		return fmt.Errorf("%s: halyard-mcp ended", method)
	case <-time.After(90 * time.Second):
		return fmt.Errorf("%s: no answer in 90 s", method)
	}
}

// Answer is a tool's answer: its text and whether it is an error.
type Answer struct {
	Text    string `json:"text"`
	IsError bool   `json:"is_error"`
}

// Tool calls a tool as the model would.
func (m *MCP) Tool(name string, args map[string]any) (Answer, error) {
	var res struct {
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
		IsError bool `json:"isError"`
	}
	if args == nil {
		args = map[string]any{}
	}
	if err := m.request("tools/call", map[string]any{"name": name, "arguments": args}, &res); err != nil {
		return Answer{}, err
	}
	var b strings.Builder
	for _, c := range res.Content {
		if c.Type == "text" {
			b.WriteString(c.Text)
		}
	}
	return Answer{Text: b.String(), IsError: res.IsError}, nil
}

func (m *MCP) Has(tool string) bool {
	for _, t := range m.Tools {
		if t == tool {
			return true
		}
	}
	return false
}

// Close ends the session the way an AI app does: stdin closes; the process
// is killed if it does not end.
func (m *MCP) Close() {
	if m == nil {
		return
	}
	_ = m.in.Close()
	if m.run.Wait(5*time.Second) < 0 {
		m.run.Kill()
	}
}

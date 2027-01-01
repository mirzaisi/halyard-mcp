package update

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Repo is the one place releases come from.
const Repo = "mirzaisi/halyard-mcp"

// ReleasePage is the page the window opens in the person's browser when it
// cannot update by itself (no release key yet, macOS, Linux).
const ReleasePage = "https://github.com/" + Repo + "/releases/latest"

// UserAgent is the same on every computer: no version, no id.
const UserAgent = "Halyard"

// Limits on what is read from the network.
const (
	maxAnswer    = 1 << 20   // the release description from GitHub's API
	MaxInstaller = 300 << 20 // the setup program
)

// Source is where releases are looked up. The zero value is GitHub; tests
// point it at a local server.
type Source struct {
	API      string   // default https://api.github.com
	Download string   // default https://github.com
	Repo     string   // default Repo
	Hosts    []string // hosts a request or a redirect may reach; default GitHub's own
	// TLS is for tests (the local server's certificate). Nil: the system's roots.
	TLS *tls.Config
}

// githubHosts are GitHub's API, its pages and the hosts its release
// downloads redirect to.
var githubHosts = []string{"api.github.com", "github.com", "objects.githubusercontent.com", "release-assets.githubusercontent.com"}

func (s Source) api() string {
	if s.API != "" {
		return strings.TrimRight(s.API, "/")
	}
	return "https://api.github.com"
}

func (s Source) download() string {
	if s.Download != "" {
		return strings.TrimRight(s.Download, "/")
	}
	return "https://github.com"
}

func (s Source) repo() string {
	if s.Repo != "" {
		return s.Repo
	}
	return Repo
}

// allowed: HTTPS to one of the hosts, nothing else.
func (s Source) allowed(u *url.URL) bool {
	if u == nil || u.Scheme != "https" || u.User != nil {
		return false
	}
	hosts := s.Hosts
	if hosts == nil {
		hosts = githubHosts
	}
	for _, h := range hosts {
		if strings.EqualFold(u.Host, h) {
			return true
		}
	}
	return false
}

var (
	errNotAllowed = errors.New("update: address not allowed")
	errAnswer     = errors.New("update: the answer could not be read")
	errTooLarge   = errors.New("update: too large")
	errSize       = errors.New("update: the file has another size than the release says")
)

// client makes one request at a time: HTTPS only, redirects only to the
// allowed hosts, no cookies, no referrer.
func (s Source) client() *http.Client {
	tr := &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		TLSClientConfig:       &tls.Config{MinVersion: tls.VersionTLS12},
		TLSHandshakeTimeout:   20 * time.Second,
		ResponseHeaderTimeout: 30 * time.Second,
		IdleConnTimeout:       10 * time.Second,
		MaxIdleConns:          1,
		ForceAttemptHTTP2:     true,
	}
	if s.TLS != nil {
		tr.TLSClientConfig = s.TLS.Clone()
		tr.TLSClientConfig.MinVersion = tls.VersionTLS12
		tr.Proxy = nil
	}
	return &http.Client{Transport: tr, CheckRedirect: func(r *http.Request, via []*http.Request) error {
		if len(via) >= 5 || !s.allowed(r.URL) {
			return errNotAllowed
		}
		r.Header.Del("Referer")
		return nil
	}}
}

// get makes one GET with the fixed headers.
func (s Source) get(ctx context.Context, c *http.Client, u, accept string) (*http.Response, error) {
	pu, err := url.Parse(u)
	if err != nil || !s.allowed(pu) {
		return nil, errNotAllowed
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", UserAgent)
	req.Header.Set("Accept", accept)
	resp, err := c.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return nil, fmt.Errorf("%w: HTTP %d", errAnswer, resp.StatusCode)
	}
	return resp, nil
}

// Found is the newest release as GitHub describes it.
type Found struct {
	Version   string `json:"version"`
	Tag       string `json:"tag"`
	Notes     string `json:"notes"`
	Published string `json:"published,omitempty"`
	// Setup is the Windows setup program's size, 0 when the release has
	// none or no signature file for it.
	Setup int64 `json:"setup,omitempty"`
}

// SetupName is the Windows setup program of a version.
func SetupName(ver string) string { return "Halyard-Setup-" + ver + ".exe" }

type apiRelease struct {
	TagName     string `json:"tag_name"`
	Body        string `json:"body"`
	Draft       bool   `json:"draft"`
	Prerelease  bool   `json:"prerelease"`
	PublishedAt string `json:"published_at"`
	Assets      []struct {
		Name string `json:"name"`
		Size int64  `json:"size"`
	} `json:"assets"`
}

// latest asks GitHub for the newest release. It returns nil without an
// error when that release is a draft, a pre-release or has no release
// version in its tag: nothing is offered then.
func (s Source) latest(ctx context.Context) (*Found, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	c := s.client()
	defer c.CloseIdleConnections()
	resp, err := s.get(ctx, c, s.api()+"/repos/"+s.repo()+"/releases/latest", "application/vnd.github+json")
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxAnswer+1))
	if err != nil {
		return nil, err
	}
	if len(body) > maxAnswer {
		return nil, errTooLarge
	}
	var rel apiRelease
	if err := json.Unmarshal(body, &rel); err != nil {
		return nil, errAnswer
	}
	if rel.TagName == "" {
		return nil, errAnswer
	}
	v, ok := parseVersion(rel.TagName)
	if rel.Draft || rel.Prerelease || !ok {
		return nil, nil
	}
	f := &Found{Version: v.String(), Tag: rel.TagName, Notes: firstLines(rel.Body), Published: rel.PublishedAt}
	if !tagOK(rel.TagName) {
		return nil, nil
	}
	var setup int64
	sig := false
	for _, a := range rel.Assets {
		switch a.Name {
		case SetupName(f.Version):
			setup = a.Size
		case SetupName(f.Version) + SigSuffix:
			sig = a.Size > 0 && a.Size <= maxSig
		}
	}
	if sig && setup > 0 && setup <= MaxInstaller {
		f.Setup = setup
	}
	return f, nil
}

// tagOK: the tag goes into a download address, so only "v" and the
// version's digits and dots.
func tagOK(tag string) bool {
	for _, c := range tag {
		if !(c >= '0' && c <= '9' || c == '.' || c == 'v') {
			return false
		}
	}
	return true
}

// fileURL is a release file's download address, built here from the tag and
// the name: no address from the answer is ever followed.
func (s Source) fileURL(tag, name string) string {
	return s.download() + "/" + s.repo() + "/releases/download/" + url.PathEscape(tag) + "/" + url.PathEscape(name)
}

// fetch downloads one release file into w. It refuses more than limit bytes
// and, when want > 0, any other size than want. progress gets the bytes so
// far.
func (s Source) fetch(ctx context.Context, tag, name string, limit, want int64, w io.Writer, progress func(int64)) error {
	c := s.client()
	defer c.CloseIdleConnections()
	resp, err := s.get(ctx, c, s.fileURL(tag, name), "application/octet-stream")
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.ContentLength > limit {
		return errTooLarge
	}
	var n int64
	buf := make([]byte, 64<<10)
	r := io.LimitReader(resp.Body, limit+1)
	for {
		k, rerr := r.Read(buf)
		if k > 0 {
			n += int64(k)
			if n > limit {
				return errTooLarge
			}
			if _, err := w.Write(buf[:k]); err != nil {
				return err
			}
			if progress != nil {
				progress(n)
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			return rerr
		}
	}
	if want > 0 && n != want {
		return errSize
	}
	return nil
}

// firstLines is the start of the release's description, as plain text: at
// most six lines and 600 characters, without control characters and
// without the marks of headings and list items.
func firstLines(body string) string {
	var out []string
	n := 0
	for _, line := range strings.Split(strings.ReplaceAll(body, "\r\n", "\n"), "\n") {
		line = strings.Map(func(r rune) rune {
			if r < 0x20 || r == 0x7f || (r >= 0x80 && r < 0xa0) {
				return -1
			}
			return r
		}, line)
		line = strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(line), "#*->"))
		if line == "" {
			continue
		}
		if rs := []rune(line); n+len(rs) > 600 {
			if left := 600 - n; left > 0 {
				out = append(out, string(rs[:left])+"…")
			}
			break
		}
		n += len([]rune(line))
		out = append(out, line)
		if len(out) == 6 {
			break
		}
	}
	return strings.Join(out, "\n")
}

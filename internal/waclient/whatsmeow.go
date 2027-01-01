package waclient

import (
	"context"
	"database/sql"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"time"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waCompanionReg"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/proto/waHistorySync"
	"go.mau.fi/whatsmeow/proto/waWeb"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/store/sqlstore"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	waLog "go.mau.fi/whatsmeow/util/log"
	"google.golang.org/protobuf/proto"
)

// Options configures the real client.
type Options struct {
	// DB holds the session tables (in the same encrypted store as the
	// archive). It must have foreign keys on.
	DB          *sql.DB
	Log         waLog.Logger
	DeviceName  string // shown on the phone's "Linked devices" list
	FullHistory bool   // history depth requested at pairing time
	// HistoryMaxBytes caps a history chunk body (default 512 MB).
	HistoryMaxBytes int64
}

type real struct {
	cli          *whatsmeow.Client
	container    *sqlstore.Container
	historyLimit int64
}

// Open builds the whatsmeow client on the session tables in opts.DB.
func Open(ctx context.Context, opts Options) (Client, error) {
	store.SetOSInfo(opts.DeviceName, [3]uint32{10, 0, 0})
	store.DeviceProps.PlatformType = waCompanionReg.DeviceProps_DESKTOP.Enum()
	store.DeviceProps.RequireFullSync = proto.Bool(opts.FullHistory)

	// Keep up with the WhatsApp Web version so we do not get "client outdated".
	vctx, vcancel := context.WithTimeout(ctx, 20*time.Second)
	if v, err := whatsmeow.GetLatestVersion(vctx, http.DefaultClient); err == nil && v != nil {
		store.SetWAVersion(*v)
	} else if err != nil && opts.Log != nil {
		opts.Log.Warnf("could not fetch latest WA version (using built-in): %v", err)
	}
	vcancel()

	container := sqlstore.NewWithDB(opts.DB, "sqlite3", subLog(opts.Log, "store"))
	if err := container.Upgrade(ctx); err != nil {
		return nil, fmt.Errorf("session store: %w", err)
	}
	device, err := container.GetFirstDevice(ctx)
	if err != nil {
		return nil, fmt.Errorf("get device: %w", err)
	}
	cli := newClient(device, opts)
	limit := opts.HistoryMaxBytes
	if limit <= 0 {
		limit = 512 << 20
	}
	return &real{cli: cli, container: container, historyLimit: limit}, nil
}

// newClient builds the whatsmeow client with Halyard's settings.
func newClient(device *store.Device, opts Options) *whatsmeow.Client {
	cli := whatsmeow.NewClient(device, subLog(opts.Log, "client"))
	cli.EnableAutoReconnect = true
	cli.InitialAutoReconnect = true
	// Ack a message only after it has been committed to the archive.
	cli.SynchronousAck = true
	cli.EnableDecryptedEventBuffer = true
	cli.AutomaticMessageRerequestFromPhone = true
	// We download history blobs ourselves, store them durably, and only then
	// acknowledge them (whatsmeow's automatic mode acks before processing).
	cli.ManualHistorySyncDownload = true
	cli.DisableManualHistorySyncReceipt = true
	cli.AutoReconnectHook = func(err error) bool {
		if opts.Log != nil {
			opts.Log.Warnf("auto-reconnect attempt failed: %v", err)
		}
		return true
	}
	cli.SetMediaHTTPClient(BoundedHTTPClient())
	// Keep the messages we sent in the (encrypted) session store for 7 days,
	// so a recipient's device that could not decrypt one and asks again gets
	// the same message, also after a daemon restart. This is
	// the library's own retry answer for the same message id, never a new
	// send; the library re-encrypts only what was approved and sent.
	cli.UseRetryMessageStore = true
	return cli
}

func subLog(l waLog.Logger, m string) waLog.Logger {
	if l == nil {
		return waLog.Noop
	}
	return l.Sub(m)
}

func (r *real) Connect(ctx context.Context) error { return r.cli.ConnectContext(ctx) }
func (r *real) Disconnect()                       { r.cli.Disconnect() }
func (r *real) IsConnected() bool                 { return r.cli.IsConnected() }
func (r *real) IsLoggedIn() bool                  { return r.cli.IsLoggedIn() }

func (r *real) QRChannel(ctx context.Context) (<-chan QRItem, error) {
	in, err := r.cli.GetQRChannel(ctx)
	if err != nil {
		return nil, err
	}
	out := make(chan QRItem)
	go func() {
		defer close(out)
		for it := range in {
			out <- QRItem{Event: it.Event, Code: it.Code, Timeout: it.Timeout, Err: it.Error}
		}
	}()
	return out, nil
}

func (r *real) SetEventHandler(h func(evt any) bool) {
	r.cli.AddEventHandlerWithSuccessStatus(h)
}

func (r *real) Download(ctx context.Context, msg DownloadableMessage, maxBytes int64) ([]byte, error) {
	return r.cli.Download(WithBodyLimit(ctx, maxBytes), msg)
}

func (r *real) DownloadHistorySync(ctx context.Context, n *waE2E.HistorySyncNotification) (*waHistorySync.HistorySync, error) {
	return r.cli.DownloadHistorySync(WithBodyLimit(ctx, r.historyLimit), n, true)
}

func (r *real) ParseWebMessage(chat types.JID, wm *waWeb.WebMessageInfo) (*events.Message, error) {
	return r.cli.ParseWebMessage(chat, wm)
}

func (r *real) AckHistorySync(ctx context.Context, id types.MessageID) error {
	return r.cli.SendProtocolMessageReceipt(ctx, id, types.ReceiptTypeHistorySync)
}

func (r *real) RequestHistoryReupload(ctx context.Context, id types.MessageID, mediaKey []byte) error {
	return r.cli.SendHistorySyncServerErrorReceipt(ctx, id, mediaKey)
}

func (r *real) JoinedGroups(ctx context.Context) ([]Group, error) {
	gs, err := r.cli.GetJoinedGroups(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]Group, 0, len(gs))
	for _, g := range gs {
		out = append(out, Group{JID: g.JID, Name: g.GroupName.Name})
	}
	return out, nil
}

func (r *real) GroupMembers(ctx context.Context, group types.JID) ([]Participant, error) {
	g, err := r.cli.GetGroupInfo(ctx, group)
	if err != nil {
		return nil, err
	}
	out := make([]Participant, 0, len(g.Participants))
	for _, p := range g.Participants {
		out = append(out, Participant{JID: p.JID.ToNonAD(), PN: p.PhoneNumber.ToNonAD(), LID: p.LID.ToNonAD()})
	}
	return out, nil
}

func (r *real) Contacts(ctx context.Context) (map[types.JID]types.ContactInfo, error) {
	return r.cli.Store.Contacts.GetAllContacts(ctx)
}

func (r *real) PNForLID(ctx context.Context, lid types.JID) (types.JID, error) {
	return r.cli.Store.LIDs.GetPNForLID(ctx, lid)
}

func (r *real) OwnID() (pn, lid types.JID) {
	if r.cli.Store.ID != nil {
		pn = r.cli.Store.ID.ToNonAD()
	}
	if !r.cli.Store.LID.IsEmpty() {
		lid = r.cli.Store.LID.ToNonAD()
	}
	return pn, lid
}

// ---- bounded media transport ----

type limitKey struct{}

// WithBodyLimit makes BoundedHTTPClient refuse response bodies over n bytes.
func WithBodyLimit(ctx context.Context, n int64) context.Context {
	return context.WithValue(ctx, limitKey{}, n)
}

// DefaultBodyLimit applies when a request carries no limit.
const DefaultBodyLimit = 512 << 20

// BoundedHTTPClient returns an HTTP client whose response bodies stop with
// ErrTooLarge past the limit in the request context. The declared
// Content-Length is checked first, but the real cap is on the bytes read, so
// a sender cannot exhaust memory by lying about the file size.
func BoundedHTTPClient() *http.Client {
	base := http.DefaultTransport.(*http.Transport).Clone()
	base.ResponseHeaderTimeout = 60 * time.Second
	return &http.Client{Transport: &boundedTransport{base: base}}
}

type boundedTransport struct{ base http.RoundTripper }

func (t *boundedTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	limit := int64(DefaultBodyLimit)
	if v, ok := req.Context().Value(limitKey{}).(int64); ok && v > 0 {
		limit = v
	}
	resp, err := t.base.RoundTrip(req)
	if err != nil {
		return nil, err
	}
	if cl := resp.Header.Get("Content-Length"); cl != "" {
		if n, err := strconv.ParseInt(cl, 10, 64); err == nil && n > limit {
			resp.Body.Close()
			return nil, fmt.Errorf("%w (%d bytes announced)", ErrTooLarge, n)
		}
	}
	resp.Body = &limitedBody{rc: resp.Body, left: limit}
	return resp, nil
}

type limitedBody struct {
	rc   io.ReadCloser
	left int64
}

func (b *limitedBody) Read(p []byte) (int, error) {
	if b.left <= 0 {
		// one more byte means the body is too large
		var one [1]byte
		if n, _ := b.rc.Read(one[:]); n > 0 {
			return 0, ErrTooLarge
		}
		return 0, io.EOF
	}
	if int64(len(p)) > b.left {
		p = p[:b.left]
	}
	n, err := b.rc.Read(p)
	b.left -= int64(n)
	return n, err
}

func (b *limitedBody) Close() error { return b.rc.Close() }

// ParseWebMessageAs parses a history entry with whatsmeow's own parser, for
// an account with the given phone-number and LID JIDs, without a connection
// or a store (the parser reads only the own ids). The fake client uses it,
// so tests see the real shapes: the own LID as sender in LID chats, the
// participant rules in groups, an error for a group entry without a sender,
// and 1970 for a zero timestamp.
func ParseWebMessageAs(pn, lid, chat types.JID, wm *waWeb.WebMessageInfo) (*events.Message, error) {
	dev := &store.Device{LID: lid}
	if !pn.IsEmpty() {
		id := pn
		dev.ID = &id
	}
	return (&whatsmeow.Client{Store: dev}).ParseWebMessage(chat, wm)
}

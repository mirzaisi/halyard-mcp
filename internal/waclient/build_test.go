package waclient

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"path/filepath"
	"slices"
	"testing"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"

	"halyard/internal/approval"
	"halyard/internal/archive"
	"halyard/internal/draft"
	"halyard/internal/draft/drafttest"
)

// Made-up account, chats and members (numbers from +1 555 01xx).
const (
	ownPN    = "15550100@s.whatsapp.net"
	alicePN  = "15550101@s.whatsapp.net"
	lidGroup = "120363000000000010@g.us" // a group that uses private ids (LIDs)
	pnGroup  = "120363000000000011@g.us" // a group that uses phone numbers
	adaLID   = "100000000000001@lid"
	adaPN    = "15550102@s.whatsapp.net"
	bobLID   = "100000000000002@lid"
)

// builder runs buildMessage on what a real press approves: the manager
// hands its sender a *approval.Approved, the sender takes the payload and
// builds the message with a recording upload.
type builder struct {
	msg     *waE2E.Message
	err     error
	uploads []upload
	upErr   error
}

type upload struct {
	data []byte
	mt   whatsmeow.MediaType
}

func (b *builder) SendApproved(ctx context.Context, p *approval.Approved) (approval.Receipt, error) {
	pl, err := p.TakeSend()
	if err != nil {
		return approval.Receipt{}, err
	}
	b.msg, b.err = buildMessage(ctx, p, pl, func(ctx context.Context, data []byte, mt whatsmeow.MediaType) (whatsmeow.UploadResponse, error) {
		b.uploads = append(b.uploads, upload{bytes.Clone(data), mt})
		if b.upErr != nil {
			return whatsmeow.UploadResponse{}, b.upErr
		}
		sum := sha256.Sum256(data)
		return whatsmeow.UploadResponse{URL: "https://mmg.example.invalid/x", DirectPath: "/v/t62/x", MediaKey: []byte("media-key-32-bytes-made-up-value"),
			FileEncSHA256: []byte("enc-sha"), FileSHA256: sum[:], FileLength: uint64(len(data))}, nil
	})
	if b.err != nil { // as SendApproved: nothing left this computer
		return approval.Receipt{}, notSent("upload failed: %v", b.err)
	}
	return approval.Receipt{MsgID: "3EB0BUILD"}, nil
}

func newBuilderManager(t *testing.T, b *builder) *approval.Manager {
	t.Helper()
	k := make([]byte, 32)
	_, _ = rand.Read(k)
	db, err := archive.Open(filepath.Join(t.TempDir(), "store.db"), k, true)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return approval.New(approval.Options{DB: db, Sender: func() approval.Sender { return b }, Account: func() string { return ownPN },
		Resolve: func(ctx context.Context, to string) (approval.Recipient, error) {
			switch to {
			case alicePN:
				return approval.Recipient{JID: alicePN, Name: "Alice Example", NameSource: "address book", ChatType: "person", WrittenBefore: true}, nil
			case lidGroup, pnGroup:
				return approval.Recipient{JID: to, Name: "Test Group", NameSource: "group subject", ChatType: "group", WrittenBefore: true}, nil
			}
			return approval.Recipient{}, errors.New("no such chat")
		},
		Members: func(ctx context.Context, group string) ([]approval.Member, error) {
			if group == lidGroup {
				return []approval.Member{{JID: adaLID, LID: adaLID, PN: adaPN, Name: "Ada Example", Number: "+15550102"}, {JID: bobLID, LID: bobLID, Name: "~Bob"}}, nil
			}
			return []approval.Member{{JID: adaPN, PN: adaPN, Name: "Ada Example", Number: "+15550102"}}, nil
		},
	})
}

// build drafts in, presses Send in the window, and returns what was built.
func build(t *testing.T, in approval.DraftIn) *builder {
	t.Helper()
	b := &builder{}
	m := newBuilderManager(t, b)
	v, err := m.CreateDraft(context.Background(), in)
	if err != nil {
		t.Fatalf("draft: %v", err)
	}
	o, err := m.Open(context.Background(), v.ID, approval.PlaceWindow)
	if err != nil {
		t.Fatal(err)
	}
	out, err := m.Approve(context.Background(), approval.Press{ID: v.ID, Hash: o.Hash, Token: o.Token, Place: approval.PlaceWindow})
	if err != nil {
		t.Fatalf("press: %v", err)
	}
	if out.State != "sent" || b.err != nil {
		t.Fatalf("outcome %+v, build error %v", out, b.err)
	}
	return b
}

func pngBytes(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			img.Set(x, y, color.NRGBA{20, 120, 220, 255})
		}
	}
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// checkMedia compares the upload and the media fields every file message
// carries with the approved bytes.
func checkMedia(t *testing.T, b *builder, data []byte, mt whatsmeow.MediaType, url, path *string, key, enc, sha []byte, n *uint64) {
	t.Helper()
	if len(b.uploads) != 1 || !bytes.Equal(b.uploads[0].data, data) || b.uploads[0].mt != mt {
		t.Fatalf("upload: %d uploads, kind %v", len(b.uploads), b.uploads)
	}
	sum := sha256.Sum256(data)
	if url == nil || *url != "https://mmg.example.invalid/x" || path == nil || *path != "/v/t62/x" || string(key) != "media-key-32-bytes-made-up-value" ||
		string(enc) != "enc-sha" || !bytes.Equal(sha, sum[:]) || n == nil || *n != uint64(len(data)) {
		t.Fatal("media fields are not the upload's")
	}
}

func TestBuildText(t *testing.T) {
	b := build(t, approval.DraftIn{To: alicePN, Text: "See you at 7, @Bob"})
	m := b.msg
	if m.GetConversation() != "See you at 7, @Bob" || m.ExtendedTextMessage != nil || len(b.uploads) != 0 {
		t.Fatalf("plain text: %v", m)
	}
}

func TestBuildTextWithTags(t *testing.T) {
	// a LID group: the text names the member by private id, the mention too
	b := build(t, approval.DraftIn{To: lidGroup, Text: "@Ada Example and @+1 555 0102, see the plan", Tags: []string{"Ada Example", "+1 555 0102"}})
	et := b.msg.GetExtendedTextMessage()
	if b.msg.Conversation != nil || et == nil || et.GetText() != "@100000000000001 and @100000000000001, see the plan" {
		t.Fatalf("text: %v", b.msg)
	}
	ci := et.GetContextInfo()
	if !slices.Equal(ci.GetMentionedJID(), []string{adaLID}) || ci.NonJIDMentions != nil {
		t.Fatalf("mentions: %v", ci)
	}
	// a phone-number group: the number
	b = build(t, approval.DraftIn{To: pnGroup, Text: "Thanks @Ada Example!", Tags: []string{"@Ada Example"}})
	et = b.msg.GetExtendedTextMessage()
	if et.GetText() != "Thanks @15550102!" || !slices.Equal(et.GetContextInfo().GetMentionedJID(), []string{adaPN}) {
		t.Fatalf("pn group: %v", b.msg)
	}
	// everyone: one non-id mention, "@all" stays in the text
	b = build(t, approval.DraftIn{To: lidGroup, Text: "@all the meeting moved", TagEveryone: true})
	et = b.msg.GetExtendedTextMessage()
	if et.GetText() != "@all the meeting moved" || et.GetContextInfo().GetNonJIDMentions() != 1 || len(et.GetContextInfo().GetMentionedJID()) != 0 {
		t.Fatalf("everyone: %v", b.msg)
	}
}

func TestBuildImage(t *testing.T) {
	data := pngBytes(t, 300, 150)
	b := build(t, approval.DraftIn{To: lidGroup, Text: "for @Bob", Tags: []string{"Bob"}, FileName: "plan.png", File: data})
	im := b.msg.GetImageMessage()
	if im == nil {
		t.Fatalf("no image message: %v", b.msg)
	}
	checkMedia(t, b, data, whatsmeow.MediaImage, im.URL, im.DirectPath, im.MediaKey, im.FileEncSHA256, im.FileSHA256, im.FileLength)
	if im.GetCaption() != "for @100000000000002" || im.GetMimetype() != "image/png" || im.GetWidth() != 300 || im.GetHeight() != 150 {
		t.Fatalf("image fields: %v", im)
	}
	if !slices.Equal(im.GetContextInfo().GetMentionedJID(), []string{bobLID}) {
		t.Fatalf("caption mentions: %v", im.GetContextInfo())
	}
	th, err := jpeg.Decode(bytes.NewReader(im.GetJPEGThumbnail()))
	if err != nil || th.Bounds().Dx() != draft.ThumbSide || th.Bounds().Dy() != draft.ThumbSide/2 {
		t.Fatalf("thumbnail: %v", err)
	}
	// a WebP photo: no size, no preview, the bytes as approved
	webp := []byte("RIFF\x10\x00\x00\x00WEBPVP8 body")
	b = build(t, approval.DraftIn{To: alicePN, FileName: "pic.webp", File: webp})
	im = b.msg.GetImageMessage()
	checkMedia(t, b, webp, whatsmeow.MediaImage, im.URL, im.DirectPath, im.MediaKey, im.FileEncSHA256, im.FileSHA256, im.FileLength)
	if im.Width != nil || im.JPEGThumbnail != nil || im.Caption != nil || im.ContextInfo != nil {
		t.Fatalf("webp: %v", im)
	}
}

func TestBuildVideoAndDocuments(t *testing.T) {
	mp4 := []byte("\x00\x00\x00\x18ftypisom mp4 body")
	b := build(t, approval.DraftIn{To: alicePN, Text: "the clip", FileName: "clip.mp4", File: mp4})
	vm := b.msg.GetVideoMessage()
	checkMedia(t, b, mp4, whatsmeow.MediaVideo, vm.URL, vm.DirectPath, vm.MediaKey, vm.FileEncSHA256, vm.FileSHA256, vm.FileLength)
	if vm.GetCaption() != "the clip" || vm.GetMimetype() != "video/mp4" || vm.ContextInfo != nil {
		t.Fatalf("video: %v", vm)
	}
	docs := []struct {
		name, mime string
		data       []byte
	}{
		{"report.pdf", "application/pdf", []byte("%PDF-1.7 report")},
		{"letter.docx", draft.MIMEDocx, drafttest.Docx()},
		{"table.csv", draft.MIMECSV, []byte("a,b\n1,2\n")},
		{"bundle.zip", draft.MIMEZip, drafttest.Zip(map[string]string{"notes/a.txt": "a"})},
	}
	for _, d := range docs {
		b := build(t, approval.DraftIn{To: pnGroup, Text: "@all please read", TagEveryone: true, FileName: d.name, File: d.data})
		dm := b.msg.GetDocumentMessage()
		if dm == nil {
			t.Fatalf("%s: %v", d.name, b.msg)
		}
		checkMedia(t, b, d.data, whatsmeow.MediaDocument, dm.URL, dm.DirectPath, dm.MediaKey, dm.FileEncSHA256, dm.FileSHA256, dm.FileLength)
		if dm.GetFileName() != d.name || dm.GetTitle() != d.name || dm.GetMimetype() != d.mime || dm.GetCaption() != "@all please read" ||
			dm.GetContextInfo().GetNonJIDMentions() != 1 {
			t.Fatalf("%s: %v", d.name, dm)
		}
	}
}

func TestBuildAudio(t *testing.T) {
	voice := drafttest.Opus(3)
	b := build(t, approval.DraftIn{To: alicePN, FileName: "memo.ogg", File: voice})
	am := b.msg.GetAudioMessage()
	if am == nil {
		t.Fatalf("no audio message: %v", b.msg)
	}
	checkMedia(t, b, voice, whatsmeow.MediaAudio, am.URL, am.DirectPath, am.MediaKey, am.FileEncSHA256, am.FileSHA256, am.FileLength)
	if !am.GetPTT() || am.GetSeconds() != 3 || am.GetMimetype() != "audio/ogg; codecs=opus" || len(am.GetWaveform()) != 64 {
		t.Fatalf("voice: %v", am)
	}
	mp3 := drafttest.MP3(200, false) // 5.2 s
	b = build(t, approval.DraftIn{To: alicePN, FileName: "song.mp3", File: mp3})
	am = b.msg.GetAudioMessage()
	checkMedia(t, b, mp3, whatsmeow.MediaAudio, am.URL, am.DirectPath, am.MediaKey, am.FileEncSHA256, am.FileSHA256, am.FileLength)
	if am.PTT == nil || am.GetPTT() || am.GetSeconds() != 5 || am.GetMimetype() != "audio/mpeg" || am.Waveform != nil {
		t.Fatalf("mp3: %v", am)
	}
	m4a := drafttest.M4A("soun", 42)
	b = build(t, approval.DraftIn{To: alicePN, FileName: "talk.m4a", File: m4a})
	if am = b.msg.GetAudioMessage(); am.GetPTT() || am.GetSeconds() != 42 || am.GetMimetype() != "audio/mp4" {
		t.Fatalf("m4a: %v", am)
	}
}

// Nothing is built from an approval that is not one, and an upload error
// stops the message.
func TestBuildRefuses(t *testing.T) {
	if _, err := buildMessage(context.Background(), &approval.Approved{}, approval.SendPayload{Text: "x"}, nil); !errors.Is(err, approval.ErrNotApproved) {
		t.Fatalf("hand-made approval: %v", err)
	}
	b := &builder{upErr: errors.New("network down")}
	m := newBuilderManager(t, b)
	v, err := m.CreateDraft(context.Background(), approval.DraftIn{To: alicePN, FileName: "report.pdf", File: []byte("%PDF-1.7 x")})
	if err != nil {
		t.Fatal(err)
	}
	o, _ := m.Open(context.Background(), v.ID, approval.PlaceWindow)
	out, err := m.Approve(context.Background(), approval.Press{ID: v.ID, Hash: o.Hash, Token: o.Token, Place: approval.PlaceWindow})
	if err != nil || out.State != "not_sent" || b.msg != nil {
		t.Fatalf("upload error: %+v %v", out, err)
	}
	// a voice message never carries text
	pl := approval.SendPayload{Text: "hi", File: drafttest.Opus(1), FileMIME: draft.MIMEVoice, FileName: "memo.ogg"}
	if _, err := buildMessage(context.Background(), validApproval(t), pl, nil); err == nil {
		t.Fatal("voice with text built")
	}
}

// validApproval is a real approval of a text draft, not yet taken.
func validApproval(t *testing.T) *approval.Approved {
	t.Helper()
	var got *approval.Approved
	keep := senderFunc(func(ctx context.Context, p *approval.Approved) (approval.Receipt, error) {
		got = p
		return approval.Receipt{MsgID: "x"}, nil
	})
	k := make([]byte, 32)
	_, _ = rand.Read(k)
	db, err := archive.Open(filepath.Join(t.TempDir(), "s.db"), k, true)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	m := approval.New(approval.Options{DB: db, Sender: func() approval.Sender { return keep }, Account: func() string { return ownPN },
		Resolve: func(context.Context, string) (approval.Recipient, error) {
			return approval.Recipient{JID: alicePN, ChatType: "person"}, nil
		}})
	v, err := m.CreateDraft(context.Background(), approval.DraftIn{To: alicePN, Text: "hello"})
	if err != nil {
		t.Fatal(err)
	}
	o, _ := m.Open(context.Background(), v.ID, approval.PlaceWindow)
	if _, err := m.Approve(context.Background(), approval.Press{ID: v.ID, Hash: o.Hash, Token: o.Token, Place: approval.PlaceWindow}); err != nil || got == nil {
		t.Fatalf("no approval: %v", err)
	}
	return got
}

type senderFunc func(ctx context.Context, p *approval.Approved) (approval.Receipt, error)

func (f senderFunc) SendApproved(ctx context.Context, p *approval.Approved) (approval.Receipt, error) {
	return f(ctx, p)
}

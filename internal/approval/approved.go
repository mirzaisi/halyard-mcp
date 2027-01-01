package approval

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strconv"
	"sync/atomic"
)

// Approved is a checked, single-use permission for one exact action. Only
// this package can make one that is valid: its fields are unexported, a
// zero or hand-made value has valid == false, and every payload can be
// taken out once. internal/waclient's send and logout functions accept
// nothing else (checked by internal/guard).
type Approved struct {
	valid  bool
	kind   Kind
	hash   [32]byte
	action Action
	file   []byte // the frozen bytes whose SHA-256 is in the hashed action
	taken  atomic.Bool
	// native: a hand-over to WhatsApp's own scheduling or its taking back
	// (native.go); nil for every other approval
	native *nativeOp
}

// nativeOp is what a hand-over or a taking back names besides the hashed
// action: the message id WhatsApp knows it by and the id of its reveal key.
type nativeOp struct {
	unschedule bool
	waID, rkid string
}

// ErrNotApproved is returned for any *Approved that did not come from a
// press the manager accepted, that was already used, or that has another kind.
var ErrNotApproved = errors.New("no valid approval for this action")

// newApproved is called only after Manager.Approve accepted a press for a.
func newApproved(a *Action, file []byte) (*Approved, error) {
	h, err := a.Hash()
	if err != nil {
		return nil, err
	}
	if a.Kind == KindSend || a.Kind == KindSendLater {
		if err := checkFile(a, file); err != nil {
			return nil, err
		}
	}
	// a press on "Send later" only stores the message: its approval has the
	// kind KindSendLater, which TakeSend refuses
	return &Approved{valid: true, kind: a.Kind, hash: h, action: *a, file: file}, nil
}

// dueApproved is called only by the schedule clock (schedule.go), after it
// claimed a stored send-later action on disk (state "sending") at its time
// and checked its ground again. The approval allows that one send: its kind
// is KindSend, and TakeSend hands out the hashed send fields once.
func dueApproved(a *Action, file []byte) (*Approved, error) {
	if a.Kind != KindSendLater {
		return nil, ErrNotApproved
	}
	h, err := a.Hash()
	if err != nil {
		return nil, err
	}
	if err := checkFile(a, file); err != nil {
		return nil, err
	}
	return &Approved{valid: true, kind: KindSend, hash: h, action: *a, file: file}, nil
}

func checkFile(a *Action, file []byte) error {
	want := a.Field("file_sha256")
	if want == "" {
		if len(file) != 0 {
			return errors.New("a file is attached that is not in the draft")
		}
		return nil
	}
	sum := sha256.Sum256(file)
	if hex.EncodeToString(sum[:]) != want || strconv.Itoa(len(file)) != a.Field("file_size") {
		return errors.New("the staged file is not the file of the draft")
	}
	return nil
}

// Kind returns the approved action's kind ("" for an invalid value).
func (p *Approved) Kind() Kind {
	if p == nil || !p.valid {
		return ""
	}
	return p.kind
}

// SendPayload is what a send approval allows, exactly as shown and hashed.
type SendPayload struct {
	Sender, Recipient, Text string
	FileName, FileMIME      string
	File                    []byte // nil for a text message
	// Mentions are the members the message notifies, in the form the text
	// names them ("@" and the id's user part); MentionAll notifies everyone
	// (the text holds "@all").
	Mentions   []string
	MentionAll bool
}

// TakeSend hands out the approved message once. A second call, another kind or
// an invalid value returns ErrNotApproved.
func (p *Approved) TakeSend() (SendPayload, error) {
	if p == nil || !p.valid || p.kind != KindSend || !p.taken.CompareAndSwap(false, true) {
		return SendPayload{}, ErrNotApproved
	}
	a := &p.action
	if h, err := a.Hash(); err != nil || !bytes.Equal(h[:], p.hash[:]) {
		return SendPayload{}, ErrNotApproved
	}
	if err := checkFile(a, p.file); err != nil {
		return SendPayload{}, ErrNotApproved
	}
	out := SendPayload{Sender: a.Field("sender"), Recipient: a.Field("recipient"), Text: a.Field("text"),
		Mentions: splitMentions(a.Field("mentions")), MentionAll: a.Field("mention_all") == "1"}
	if a.Field("file_sha256") != "" {
		out.FileName, out.FileMIME, out.File = a.Field("file_name"), a.Field("file_mime"), bytes.Clone(p.file)
	}
	return out, nil
}

// NativeSchedule is what a hand-over to WhatsApp's own scheduling allows
// besides the message (native.go): the moment (Unix seconds, hashed), the
// message id and the reveal key's id. The reveal key itself is made by the
// client for the one hand-over and never stored.
type NativeSchedule struct {
	At         int64
	WAID, RKID string
}

// TakeSchedule hands out, once, the message and the moment of a send-later
// action of WhatsApp's way that the person pressed and Halyard stored
// (handOverApproved). Its message is text only: WhatsApp's way never carries
// a file (native.go). Anything else returns ErrNotApproved.
func (p *Approved) TakeSchedule() (SendPayload, NativeSchedule, error) {
	if p == nil || !p.valid || p.kind != KindSendLater || p.native == nil || p.native.unschedule || !p.taken.CompareAndSwap(false, true) {
		return SendPayload{}, NativeSchedule{}, ErrNotApproved
	}
	a := &p.action
	if h, err := a.Hash(); err != nil || !bytes.Equal(h[:], p.hash[:]) || laterWay(a) != WayWhatsApp || a.Field("file_sha256") != "" || len(p.file) != 0 {
		return SendPayload{}, NativeSchedule{}, ErrNotApproved
	}
	out := SendPayload{Sender: a.Field("sender"), Recipient: a.Field("recipient"), Text: a.Field("text"),
		Mentions: splitMentions(a.Field("mentions")), MentionAll: a.Field("mention_all") == "1"}
	return out, NativeSchedule{At: laterAt(a), WAID: p.native.waID, RKID: p.native.rkid}, nil
}

// NativeUnschedule is what taking a message back from WhatsApp's own
// scheduling names: the account that scheduled it, the chat, the message id
// and the reveal key's id.
type NativeUnschedule struct {
	Sender, Chat, WAID, RKID string
}

// TakeUnschedule hands out, once, the message a taking back names
// (unscheduleApproved). Anything else returns ErrNotApproved.
func (p *Approved) TakeUnschedule() (NativeUnschedule, error) {
	if p == nil || !p.valid || p.kind != KindSendLater || p.native == nil || !p.native.unschedule || !p.taken.CompareAndSwap(false, true) {
		return NativeUnschedule{}, ErrNotApproved
	}
	a := &p.action
	if h, err := a.Hash(); err != nil || !bytes.Equal(h[:], p.hash[:]) || laterWay(a) != WayWhatsApp {
		return NativeUnschedule{}, ErrNotApproved
	}
	return NativeUnschedule{Sender: a.Field("sender"), Chat: a.Field("recipient"), WAID: p.native.waID, RKID: p.native.rkid}, nil
}

// TakeDisconnect hands out the account a disconnect approval names, once.
func (p *Approved) TakeDisconnect() (account string, err error) {
	if p == nil || !p.valid || p.kind != KindDisconnect || !p.taken.CompareAndSwap(false, true) {
		return "", ErrNotApproved
	}
	return p.action.Field("account"), nil
}

// take marks any other kind used (for actions this package executes itself).
func (p *Approved) take(k Kind) (*Action, error) {
	if p == nil || !p.valid || p.kind != k || p.native != nil || !p.taken.CompareAndSwap(false, true) {
		return nil, ErrNotApproved
	}
	return &p.action, nil
}

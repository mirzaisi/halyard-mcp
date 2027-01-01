package wamsg

import (
	"testing"

	"go.mau.fi/whatsmeow/proto/waE2E"
	"google.golang.org/protobuf/proto"
)

func TestExtractKinds(t *testing.T) {
	m := &waE2E.Message{DocumentMessage: &waE2E.DocumentMessage{FileName: proto.String("a.pdf"), Mimetype: proto.String("application/pdf"), FileLength: proto.Uint64(10)}}
	c := Extract(m)
	if c.Kind != "document" || c.MediaName != "a.pdf" || c.Download == nil {
		t.Fatalf("%+v", c)
	}
	if sp := Classify(&waE2E.Message{ProtocolMessage: &waE2E.ProtocolMessage{Type: waE2E.ProtocolMessage_REVOKE.Enum()}}); sp == nil || sp.Kind != "revoke" {
		t.Fatalf("%+v", sp)
	}
	wrapped := &waE2E.Message{EphemeralMessage: &waE2E.FutureProofMessage{Message: &waE2E.Message{Conversation: proto.String("hi")}}}
	if Extract(Unwrap(wrapped)).Body != "hi" {
		t.Fatal("unwrap")
	}
}

func FuzzExtract(f *testing.F) {
	seed, _ := proto.Marshal(&waE2E.Message{Conversation: proto.String("x")})
	f.Add(seed)
	f.Fuzz(func(t *testing.T, b []byte) {
		var m waE2E.Message
		if proto.Unmarshal(b, &m) != nil {
			return
		}
		_ = Classify(&m)
		_ = Extract(Unwrap(&m))
	})
}

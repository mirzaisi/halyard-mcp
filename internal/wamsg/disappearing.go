package wamsg

import (
	"go.mau.fi/whatsmeow/proto/waE2E"
	"google.golang.org/protobuf/reflect/protoreflect"
)

// Expiration returns the disappearing-message timer in seconds that the
// sender's phone put into the message's context info, or 0 when there is
// none. m is the unwrapped message. The timer sits in the
// context info of whatever kind of content the message has (text, image,
// document ...), so every set field is looked at, not a fixed list.
func Expiration(m *waE2E.Message) uint32 {
	if m == nil {
		return 0
	}
	var exp uint32
	m.ProtoReflect().Range(func(fd protoreflect.FieldDescriptor, v protoreflect.Value) bool {
		if fd.Kind() != protoreflect.MessageKind || fd.IsList() || fd.IsMap() {
			return true
		}
		ci := v.Message().Descriptor().Fields().ByName("contextInfo")
		if ci == nil || ci.Kind() != protoreflect.MessageKind || !v.Message().Has(ci) {
			return true
		}
		if c, ok := v.Message().Get(ci).Message().Interface().(*waE2E.ContextInfo); ok && c.GetExpiration() > 0 {
			exp = c.GetExpiration()
			return false
		}
		return true
	})
	return exp
}

package waclient

import (
	"bytes"
	"context"
	"crypto/rand"
	"os"
	"path/filepath"
	"testing"

	"go.mau.fi/whatsmeow/proto/waAdv"
	"go.mau.fi/whatsmeow/store/sqlstore"
	"go.mau.fi/whatsmeow/types"

	"halyard/internal/archive"
)

// whatsmeow's session tables work on the encrypted store (offline: no
// connection is made), and the identity keys never reach the disk in plain.
func TestSessionTablesOnEncryptedStore(t *testing.T) {
	k := make([]byte, 32)
	_, _ = rand.Read(k)
	p := filepath.Join(t.TempDir(), "store.db")
	db, err := archive.Open(p, k, true)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	c := sqlstore.NewWithDB(db.Session, "sqlite3", nil)
	if err := c.Upgrade(ctx); err != nil {
		t.Fatalf("upgrade: %v", err)
	}
	dev, err := c.GetFirstDevice(ctx)
	if err != nil {
		t.Fatal(err)
	}
	jid := types.NewJID("15550100", types.DefaultUserServer)
	jid.Device = 7
	dev.ID = &jid
	// set at pairing in real use; synthetic here
	dev.Account = &waAdv.ADVSignedDeviceIdentity{Details: []byte("d"), AccountSignature: make([]byte, 64), AccountSignatureKey: make([]byte, 32), DeviceSignature: make([]byte, 64)}
	err = dev.Save(ctx)
	priv := dev.IdentityKey.Priv[:]
	db.Close()
	if err != nil {
		t.Fatalf("save device: %v", err)
	}

	raw, _ := os.ReadFile(p)
	if bytes.Contains(raw, priv) || bytes.Contains(raw, []byte("whatsmeow_device")) {
		t.Fatal("session data on disk in plain text")
	}
	db2, err := archive.Open(p, k, false)
	if err != nil {
		t.Fatal(err)
	}
	defer db2.Close()
	c2 := sqlstore.NewWithDB(db2.Session, "sqlite3", nil)
	if err := c2.Upgrade(ctx); err != nil {
		t.Fatal(err)
	}
	dev2, err := c2.GetFirstDevice(ctx)
	if err != nil || dev2.ID == nil || dev2.ID.User != "15550100" || !bytes.Equal(dev2.IdentityKey.Priv[:], priv) {
		t.Fatalf("device not restored: %v %v", err, dev2.ID)
	}
}

// The client keeps sent messages in the encrypted session
// store, so a retry request after a restart can be answered with the same
// message; the library's table works on our store.
func TestRetryStoreOnEncryptedStore(t *testing.T) {
	k := make([]byte, 32)
	_, _ = rand.Read(k)
	db, err := archive.Open(filepath.Join(t.TempDir(), "store.db"), k, true)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	c := sqlstore.NewWithDB(db.Session, "sqlite3", nil)
	if err := c.Upgrade(ctx); err != nil {
		t.Fatal(err)
	}
	dev, err := c.GetFirstDevice(ctx)
	if err != nil {
		t.Fatal(err)
	}
	jid := types.NewJID("15550100", types.DefaultUserServer)
	dev.ID = &jid
	dev.Account = &waAdv.ADVSignedDeviceIdentity{Details: []byte("d"), AccountSignature: make([]byte, 64), AccountSignatureKey: make([]byte, 32), DeviceSignature: make([]byte, 64)}
	if err := dev.Save(ctx); err != nil {
		t.Fatal(err)
	}
	cli := newClient(dev, Options{})
	if !cli.UseRetryMessageStore {
		t.Fatal("sent messages are not kept for retry requests")
	}
	to := types.NewJID("15550101", types.DefaultUserServer)
	if err := dev.EventBuffer.AddOutgoingEvent(ctx, to, "3EB0TEST", "wa", []byte("x")); err != nil {
		t.Fatal(err)
	}
	f, b, err := dev.EventBuffer.GetOutgoingEvent(ctx, to, types.EmptyJID, "3EB0TEST")
	if err != nil || f != "wa" || string(b) != "x" {
		t.Fatalf("retry store: %q %q %v", f, b, err)
	}
}

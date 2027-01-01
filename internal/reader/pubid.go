package reader

// Message numbers for the assistant.
//
// The archive numbers messages in the order they reach this computer, over
// all chats. Shown as they are, two readable messages would tell the
// assistant how many messages arrived elsewhere in between, and an overview
// mark would move when only a denied chat got messages. The assistant
// therefore sees a keyed permutation of the number instead: a balanced
// Feistel network over 40 bits whose round function is HMAC-SHA256 with a
// random key kept in the encrypted store. The daemon maps a number back with
// the same key. Without the key the numbers carry no order and no gaps.
//
// Compared: format-preserving encryption libraries (FF1/FF3-1, for example
// github.com/capitalone/fpe) do the same work with a standard construction,
// but would add a new module to go.mod. The
// property needed here is only that the numbers reveal no order, so the
// standard library's HMAC in a Feistel network is enough; see DESIGN.md.

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"

	"halyard/internal/archive"
)

const (
	pubBits   = 40
	pubHalf   = pubBits / 2
	pubMask   = 1<<pubHalf - 1
	pubLimit  = int64(1) << pubBits
	pubRounds = 8
	pubKeyKV  = archive.KVMessageIDKey // created by archive.Open
)

// pubIDs maps archive row ids to the numbers the assistant sees and back.
type pubIDs struct{ key []byte }

func (p *pubIDs) round(i int, half uint32) uint32 {
	m := hmac.New(sha256.New, p.key)
	var b [5]byte
	b[0] = byte(i)
	binary.BigEndian.PutUint32(b[1:], half)
	m.Write(b[:])
	return binary.BigEndian.Uint32(m.Sum(nil)[:4]) & pubMask
}

func (p *pubIDs) forward(x int64) int64 {
	l, r := uint32(x>>pubHalf)&pubMask, uint32(x)&pubMask
	for i := 0; i < pubRounds; i++ {
		l, r = r, l^p.round(i, r)
	}
	return int64(l)<<pubHalf | int64(r)
}

func (p *pubIDs) backward(y int64) int64 {
	l, r := uint32(y>>pubHalf)&pubMask, uint32(y)&pubMask
	for i := pubRounds - 1; i >= 0; i-- {
		l, r = r^p.round(i, l), l
	}
	return int64(l)<<pubHalf | int64(r)
}

// Pub returns the assistant's number for a row id (0 for none). 0 is never
// a number: the permutation walks past it.
func (p *pubIDs) Pub(rid int64) int64 {
	if p == nil || rid <= 0 || rid >= pubLimit {
		return 0
	}
	y := p.forward(rid)
	for y == 0 {
		y = p.forward(y)
	}
	return y
}

// RID returns the row id for an assistant's number, or 0 if it is none.
func (p *pubIDs) RID(pub int64) int64 {
	if p == nil || pub <= 0 || pub >= pubLimit {
		return 0
	}
	x := p.backward(pub)
	for x == 0 {
		x = p.backward(x)
	}
	return x
}

var errNoIDKey = errors.New("the message number key cannot be read")

// PublicID returns the number the assistant sees for an archive row id. It
// is for the daemon's own Go code and tests (internal/stress); no pipe
// method or tool exposes the mapping.
func (r *Reader) PublicID(ctx context.Context, rid int64) (int64, error) {
	ids, err := r.ids(ctx)
	if err != nil {
		return 0, err
	}
	return ids.Pub(rid), nil
}

// ids returns the store's number key. archive.Open creates it; the write
// here is only for a store opened by an older version without it. The key
// is read through the read pool: the single writer connection may be
// waiting for a lock that another connection holds, and reading must not
// queue behind it.
func (r *Reader) ids(ctx context.Context) (*pubIDs, error) {
	r.idMu.Lock()
	defer r.idMu.Unlock()
	if r.idKey != nil {
		return &pubIDs{key: r.idKey}, nil
	}
	read := func() []byte {
		var v string
		if r.DB.Read.QueryRowContext(ctx, `SELECT value FROM kv WHERE key = ?`, pubKeyKV).Scan(&v) != nil {
			return nil
		}
		k, err := hex.DecodeString(v)
		if err != nil || len(k) != 32 {
			return nil
		}
		return k
	}
	k := read()
	if k == nil {
		nk := make([]byte, 32)
		if _, err := rand.Read(nk); err != nil {
			return nil, errNoIDKey
		}
		_, _ = r.DB.ExecContext(ctx, `INSERT OR IGNORE INTO kv (key, value) VALUES (?, ?)`, pubKeyKV, hex.EncodeToString(nk))
		if k = read(); k == nil {
			return nil, errNoIDKey
		}
	}
	r.idKey = k
	return &pubIDs{key: k}, nil
}

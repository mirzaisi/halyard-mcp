package archive

import (
	"context"
	"testing"
)

// A store in which two credentials are active (possible before
// the one-active rule) fails closed when it is opened: both are retired and
// the next enrolment waits as after an offline reset.
func TestTwoActiveCredentialsAreRetiredAtOpen(t *testing.T) {
	db, k, p := openTest(t)
	if _, err := db.Exec(`DROP INDEX credentials_one_active`); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"01", "02"} {
		if _, err := db.Exec(`INSERT INTO credentials (cred_id, public_key, sign_count, format, att_type, enrolled_at, usable_from) VALUES (x'`+id+`', x'00', 0, 'packed', 'basic_full', 1, 1)`); err != nil {
			t.Fatal(err)
		}
	}
	db.Close()
	db, err := Open(p, k, false)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var active int
	_ = db.QueryRow(`SELECT COUNT(*) FROM credentials WHERE retired_at IS NULL`).Scan(&active)
	if active != 0 {
		t.Fatalf("%d credentials still active", active)
	}
	ctx := context.Background()
	if GetMeta(ctx, db, MetaResetWait) != "1" || GetMeta(ctx, db, MetaResetAfter) != "2" {
		t.Fatalf("reset wait not set: %q %q", GetMeta(ctx, db, MetaResetWait), GetMeta(ctx, db, MetaResetAfter))
	}
	if _, err := db.Exec(`INSERT INTO credentials (cred_id, public_key, sign_count, format, att_type, enrolled_at, usable_from) VALUES (x'03', x'00', 0, 'packed', 'basic_full', 1, 1)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO credentials (cred_id, public_key, sign_count, format, att_type, enrolled_at, usable_from) VALUES (x'04', x'00', 0, 'packed', 'basic_full', 1, 1)`); err == nil {
		t.Fatal("the index was not created again")
	}
}

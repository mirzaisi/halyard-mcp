//go:build windows

package main

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"fmt"
	"math/rand"
	"path/filepath"
	"strings"
	"time"

	"halyard/internal/archive"
	"halyard/internal/seal"
)

// Made-up people and groups. Every number is from +1 555 01xx (numbers 0110
// to 0139); names are made up and say so (Örnek, Deneme, Example, Test).
type person struct {
	n          int
	full, push string
}

func (p person) jid() string { return fmt.Sprintf("155501%02d@s.whatsapp.net", p.n) }
func (p person) lid() string { return fmt.Sprintf("100000000001%02d@lid", p.n) }

var people = func() []person {
	full := []string{"Ayşe Örnek", "Mehmet Deneme", "Fatima Example", "Yusuf Test", "Zeynep Örnek", "Ömer Deneme",
		"Leyla Example", "Can Test", "Elif Örnek", "Hasan Deneme", "Maryam Example", "İsmail Test", "Şule Örnek",
		"Gökhan Deneme", "Nour Example", "Çağla Test", "Ahmad Example", "Ümran Örnek", "Kerem Deneme", "Sara Example",
		"Ilgın Test", "Burak Örnek", "Hüda Example", "Tuğba Deneme", "Rami Test", "Selin Örnek", "Oğuz Deneme",
		"Layla Example", "Deniz Test", ""}
	push := []string{"Ayşe", "Memo", "فاطمة", "Yusuf", "Zey 🌸", "Ömer", "ليلى", "Can", "Elif", "Hasan",
		"مريم", "İsmail", "Şule", "Gökhan", "نور", "Çağla", "أحمد", "Ümran", "Kerem", "Sara", "Ilgın", "Burak",
		"هدى", "Tuğba", "رامي", "Selin", "Oğuz", "Layla", "Deniz", "Unknown 🙂"}
	var ps []person
	for i := range full {
		ps = append(ps, person{n: 10 + i, full: full[i], push: push[i]})
	}
	return ps
}()

type group struct{ jid, subject string }

var bulkGroups = []group{
	{"120363000000000101@g.us", "Aile 👨‍👩‍👧‍👦"},
	{"120363000000000102@g.us", "İş — Proje Örnek"},
	{"120363000000000103@g.us", "أصدقاء الجامعة"},
	{"120363000000000104@g.us", "Football ⚽ Sundays"},
	{"120363000000000105@g.us", "Komşular / الجيران"},
	{"120363000000000106@g.us", "Book club 📚"},
	{"120363000000000107@g.us", "Tatil planı 🏖️ 2027"},
	{"120363000000000108@g.us", "Okul velileri"},
}

func groupPeople(g int) []int {
	var out []int
	for i := range people {
		if (i+g)%3 == 0 || i == g {
			out = append(out, i)
		}
	}
	return out
}

var texts = []string{
	"Are we still on for tomorrow?", "I'll send the documents tonight.", "Running 10 minutes late, sorry!",
	"Can you call me when you're free?", "Thanks a lot, that helped.", "See you at the station at 9.",
	"Yarın görüşüyor muyuz?", "Şu an İstanbul'dayım, akşam ararım.", "Ağır bir gün oldu; çok yoruldum.",
	"Iğdır'dan dönünce konuşuruz, ışıklar kapalıydı.", "Öğleden sonra çay içelim mi? ☕", "Ödevi gönderdim, kontrol eder misin?",
	"Çarşamba günü İzmir'e gidiyoruz, şoför Şükrü Bey gelecek.", "GÜNAYDIN! Bugün hava çok güzel ☀️",
	"مرحبا، كيف حالك؟", "سأرسل لك الملف مساءً.", "هل نلتقي غدًا في المكتب؟", "شكرا جزيلا على المساعدة 🌙",
	"الاجتماع الساعة الثالثة، لا تتأخر من فضلك", "👍", "😂😂😂", "❤️", "👨‍👩‍👧‍👦 family dinner at 8",
	"🇹🇷🇸🇦🇺🇸", "🎉🎂 İyi ki doğdun!", "Toplantı 14:30'da — meeting at 2:30 PM — الاجتماع 14:30",
	"Doğrulama kodunuz: 482193. Kimseyle paylaşmayın.", "Your code is 551203", "Kart: 4111 1111 1111 1111 son kullanma 12/29",
	"Tamam 👌", "ok", "Hmm 🤔 not sure about that", "Adres: Atatürk Cad. No:12/3, Kadıköy",
	"Use this link: https://example.com/a?b=1&c=2", "*bold* _italic_ ~strike~ ```code```", "...",
}

var paragraphs = []string{
	"Dün akşamki toplantıda konuştuklarımızı özetliyorum: bütçe onaylandı, takvim iki hafta kaydı, herkes kendi bölümünü cumaya kadar gönderecek.",
	"About the trip: we land at 07:40, the rental car is booked under my name, and the hotel check-in is after 14:00. Please bring the adapters.",
	"بخصوص المشروع: أنهينا المرحلة الأولى، ونحتاج إلى مراجعة التقرير قبل يوم الخميس. أرجو إرسال ملاحظاتك.",
	"Liste: 1) süt 2) ekmek 3) yumurta 4) peynir 5) zeytin 🫒 6) domates 🍅",
	"Ich weiß nicht, ob das klappt — vielleicht nächste Woche? Ça marche aussi pour moi. ¿Y tú?",
}

func longText(r *rand.Rand) string {
	var b strings.Builder
	for b.Len() < 1500+r.Intn(3500) {
		b.WriteString(paragraphs[r.Intn(len(paragraphs))])
		if r.Intn(3) == 0 {
			b.WriteString("\n\n")
		} else {
			b.WriteString(" ")
		}
	}
	return strings.TrimSpace(b.String())
}

var reactions = []string{"❤️", "👍", "😂", "😮", "😢", "🙏", "🔥", ""}

// fillBulk adds thousands of made-up messages of a realistic shape: long
// texts, emoji, Turkish and Arabic, quotes, edits, deletions, reactions,
// media rows with sealed files on disk, failed downloads, voice messages with
// transcripts and status posts. The same data every time (a fixed seed).
func fillBulk(ctx context.Context, db *archive.DB, v *seal.Vault, mediaDir string) error {
	r := rand.New(rand.NewSource(106))
	start := time.Date(2026, 9, 1, 8, 0, 0, 0, time.UTC)
	const own = "15550100@s.whatsapp.net"
	for i, p := range people {
		if err := archive.UpsertChat(ctx, db, p.jid(), "", false, "history"); err != nil {
			return err
		}
		if err := archive.UpsertName(ctx, db, p.jid(), p.full, strings.Split(p.full+" ", " ")[0], p.push, ""); err != nil {
			return err
		}
		if i%5 == 0 {
			if err := archive.LinkJIDs(ctx, db, p.lid(), p.jid()); err != nil {
				return err
			}
		}
	}
	for _, g := range bulkGroups {
		if err := archive.UpsertChat(ctx, db, g.jid, g.subject, true, "history"); err != nil {
			return err
		}
	}
	type chat struct {
		jid     string
		senders []string
		n       int
	}
	var chats []chat
	for _, p := range people {
		chats = append(chats, chat{p.jid(), []string{p.jid()}, 120 + r.Intn(130)})
	}
	for gi, g := range bulkGroups {
		var s []string
		for _, i := range groupPeople(gi) {
			s = append(s, people[i].jid())
		}
		chats = append(chats, chat{g.jid, s, 250 + r.Intn(150)})
	}
	chats = append(chats, chat{"status@broadcast", []string{people[0].jid(), people[4].jid(), people[9].jid()}, 25})
	seq := 0
	for ci, c := range chats {
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		if err := fillChat(ctx, tx, r, ci, c.jid, c.senders, c.n, own, start, &seq, v, mediaDir, db); err != nil {
			_ = tx.Rollback()
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	return nil
}

func fillChat(ctx context.Context, tx *sql.Tx, r *rand.Rand, ci int, chatJID string, senders []string, n int, own string,
	start time.Time, seq *int, v *seal.Vault, mediaDir string, db *archive.DB) error {
	group := strings.HasSuffix(chatJID, "@g.us")
	ts := start.Add(time.Duration(r.Intn(72)) * time.Hour)
	var ids []string
	var mine, theirs []string
	type media struct {
		id, mime string
		body     []byte
	}
	var files []media
	for k := 0; k < n; k++ {
		*seq++
		id := fmt.Sprintf("3EB0%04X%06X", ci, *seq)
		ts = ts.Add(time.Duration(5+r.Intn(600)) * time.Minute)
		fromMe := chatJID != "status@broadcast" && r.Intn(3) == 0
		sender := senders[r.Intn(len(senders))]
		if fromMe {
			sender = own
		}
		m := &archive.Message{ChatJID: chatJID, MsgID: id, SenderJID: sender, FromMe: fromMe, TS: ts, Kind: "text", Source: "history"}
		if ts.After(time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC)) {
			m.Source = "live"
		}
		if group && !fromMe {
			for _, p := range people {
				if p.jid() == sender {
					m.SenderName = p.push
				}
			}
		}
		switch x := r.Intn(100); {
		case x < 6:
			m.Body = longText(r)
		case x < 10:
			kind := []string{"image", "document", "voice", "video"}[r.Intn(4)]
			m.Kind = kind
			mime := map[string]string{"image": "image/jpeg", "document": "application/pdf", "voice": "audio/ogg; codecs=opus", "video": "video/mp4"}[kind]
			m.MediaMime = mime
			if kind == "document" {
				m.MediaName = fmt.Sprintf("Rapor-Örnek-%d.pdf", k)
			}
			if kind == "image" && r.Intn(2) == 0 {
				m.Body = texts[r.Intn(len(texts))]
			}
			body := make([]byte, 512+r.Intn(48*1024))
			r.Read(body)
			copy(body, map[string][]byte{"image": {0xFF, 0xD8, 0xFF, 0xE0}, "document": []byte("%PDF-1.7"), "voice": []byte("OggS"), "video": {0, 0, 0, 0x18, 'f', 't', 'y', 'p'}}[kind])
			m.MediaSize = int64(len(body))
			if r.Intn(5) > 0 {
				files = append(files, media{id, mime, body})
			} else if err := archive.MediaFailure(ctx, tx, chatJID, id, "media download failed: 404 (made up)"); err != nil {
				return err
			}
		case x < 12:
			m.Kind = []string{"sticker", "location", "contact", "poll"}[r.Intn(4)]
			if m.Kind == "location" {
				m.Body = "41.0082,28.9784 Sultanahmet"
			}
		default:
			m.Body = texts[r.Intn(len(texts))]
		}
		if len(ids) > 3 && r.Intn(10) == 0 {
			m.QuotedID = ids[len(ids)-1-r.Intn(3)]
		}
		if _, _, err := archive.InsertMessage(ctx, tx, m); err != nil {
			return err
		}
		if m.Kind == "voice" && r.Intn(2) == 0 {
			if err := archive.InsertTranscript(ctx, tx, chatJID, id, "sesli mesaj: yarın saat üçte buluşalım", "tr", "small"); err != nil {
				return err
			}
		}
		ids = append(ids, id)
		if fromMe {
			mine = append(mine, id)
		} else {
			theirs = append(theirs, id)
		}
		ev := func(kind, target, actor, body string) error {
			*seq++
			return archive.InsertEvent(ctx, tx, &archive.Event{ChatJID: chatJID, EventMsgID: fmt.Sprintf("3EB0E%03X%06X", ci, *seq),
				TargetID: target, Kind: kind, ActorJID: actor, TS: ts.Add(time.Duration(1+r.Intn(30)) * time.Minute), Body: body, Source: m.Source})
		}
		switch x := r.Intn(100); {
		case x < 3 && m.Kind == "text":
			if err := ev("edit", id, sender, m.Body+" (düzeltme: edited ✏️)"); err != nil {
				return err
			}
		case x < 5:
			if err := ev("revoke", id, sender, ""); err != nil {
				return err
			}
		case x < 6:
			if err := ev("delete_for_me", id, own, ""); err != nil {
				return err
			}
		case x < 12 && chatJID != "status@broadcast":
			actor := own
			if fromMe {
				actor = senders[r.Intn(len(senders))]
			}
			if err := ev("reaction", id, actor, reactions[r.Intn(len(reactions))]); err != nil {
				return err
			}
		}
	}
	for _, f := range files {
		sum := sha256.Sum256([]byte(chatJID + f.id))
		path := filepath.Join(mediaDir, fmt.Sprintf("%x.sealed", sum[:8]))
		if err := v.WriteNew(path, f.body); err != nil {
			return err
		}
		if err := archive.InsertMedia(ctx, tx, chatJID, f.id, path, f.mime, int64(len(f.body))); err != nil {
			return err
		}
	}
	_ = mine
	_ = theirs
	_ = db
	return nil
}

package main

import (
	"encoding/json"
	"fmt"
	"math/rand"
	"net"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// phone : un téléphone et sa copie locale, tenue par la synchro incrémentale comme dans l'appli.
type phone struct {
	token string
	since int64
	bills map[int64]map[string]any
}

func (p *phone) sync(t *testing.T, h http.Handler) {
	path := "/projects/maison/sync"
	if p.since > 0 {
		path += "?since=" + itoa(p.since)
	}
	code, _, raw := apiDo(t, h, p.token, "GET", path, nil)
	var out struct {
		Next  int64            `json:"next_since"`
		Bills []map[string]any `json:"bills"`
		IDs   []int64          `json:"bill_ids"`
	}
	if err := json.Unmarshal(raw, &out); code != 200 || err != nil {
		t.Errorf("synchro : %d %v", code, err)
		return
	}
	for _, b := range out.Bills {
		p.bills[int64(b["id"].(float64))] = b
	}
	known := map[int64]bool{}
	for _, id := range out.IDs {
		known[id] = true
	}
	for id := range p.bills {
		if !known[id] {
			delete(p.bills, id)
		}
	}
	p.since = out.Next
}

// Un mois de foyer joué par trois téléphones, le site et un lien d'invité en même temps : envois en double, champs
// différents d'une même dépense modifiés ensemble, corbeille, répétitions. Rien de ce que le serveur a accepté ne se perd.
func TestUnMoisATrois(t *testing.T) {
	srv, _, ms := petiteSetup(t)
	var clock atomic.Int64
	clock.Store(midi("2026-10-01"))
	srv.now = func() int64 { return clock.Add(1) }
	h := srv.routes()
	phones := make([]*phone, 3)
	for i, uid := range []string{"alice", "bob", "chloe"} {
		pw, err := srv.st.NewAppPassword(uid, "téléphone", 1)
		if err != nil {
			t.Fatal(err)
		}
		if i > 0 {
			if _, err := srv.st.db.Exec(`INSERT INTO shares(project_id, type, user_id, access_level) VALUES('maison','u',?,?)`, uid, levelParticipant); err != nil {
				t.Fatal(err)
			}
		}
		phones[i] = &phone{token: pw, bills: map[int64]map[string]any{}}
	}
	who := fmt.Sprintf(`"payer_id":%d,"ower_ids":[%d,%d,%d]`, ms[0].ID, ms[0].ID, ms[1].ID, ms[2].ID)
	create := func(p *phone, key, what, more string) int64 {
		code, b, _ := apiDo(t, h, p.token, "POST", "/projects/maison/bills",
			fmt.Sprintf(`{"what":%q,"amount":10,"timestamp":%d,%s%s}`, what, clock.Load(), who, more), "Idempotency-Key", key)
		if code != 200 && code != 201 {
			t.Errorf("création : %d %v", code, b)
			return 0
		}
		return int64(b["id"].(float64))
	}
	create(phones[0], "loyer-loyer-loyer", "Loyer", `,"repeat":"w"`)

	type expect struct {
		what, comment string
		amount        float64
		deleted       bool
	}
	want := map[int64]*expect{}
	r := rand.New(rand.NewSource(1))
	for day := 0; day < 31; day++ {
		// Trois achats, chacun envoyé deux fois en même temps : la réponse s'est perdue, le téléphone recommence.
		ids := make([]int64, 6)
		together(6, func(i int) {
			ids[i] = create(phones[i%3], fmt.Sprintf("jour-%02d-telephone-%d", day, i%3), "Achat", "")
		})
		for i := 0; i < 3; i++ {
			if ids[i] != ids[i+3] {
				t.Fatalf("jour %d : envoi rejoué, dépenses %d et %d", day, ids[i], ids[i+3])
			}
		}
		// La même dépense : l'un change le libellé, l'autre le montant, le troisième écrit un commentaire ou la jette.
		id, e := ids[r.Intn(3)], &expect{fmt.Sprintf("Courses du %d", day+1), "", float64(day + 20), day%2 == 0}
		if !e.deleted {
			e.comment = fmt.Sprintf("note %d", day)
		}
		want[id] = e
		path := "/projects/maison/bills/" + itoa(id)
		repeating, err := srv.st.RepeatingBills()
		if err != nil || len(repeating) == 0 {
			t.Fatalf("jour %d : %d séries, %v", day, len(repeating), err)
		}
		together(6, func(i int) {
			code := 200
			switch i {
			case 0:
				code, _, _ = apiDo(t, h, phones[0].token, "PATCH", path, fmt.Sprintf(`{"what":%q}`, e.what))
			case 1:
				code, _, _ = apiDo(t, h, phones[1].token, "PATCH", path, fmt.Sprintf(`{"amount":%g}`, e.amount))
			case 2:
				if e.deleted {
					code, _, _ = apiDo(t, h, phones[2].token, "DELETE", path, nil)
				} else {
					code, _, _ = apiDo(t, h, phones[2].token, "PATCH", path, fmt.Sprintf(`{"comment":%q}`, e.comment))
				}
			case 3:
				phones[0].sync(t, h)
			case 4:
				if err := srv.runRepeats(); err != nil {
					t.Error(err)
				}
			}
			// Le loyer passe à la dépense suivante pendant qu'on écrit un mot sur celle d'avant.
			if i == 5 {
				code, _, _ = apiDo(t, h, phones[1].token, "PATCH", "/projects/maison/bills/"+itoa(repeating[0].ID), `{"comment":"payé"}`)
			}
			if code >= 300 {
				t.Errorf("jour %d, geste %d : %d", day, i, code)
			}
		})
		phones[1+day%2].sync(t, h)
		clock.Add(24 * 3600)
	}

	for id, e := range want {
		b, err := srv.st.Bill("maison", id)
		if err != nil {
			t.Fatal(err)
		}
		if got := (expect{b.What, b.Comment, b.Amount, b.Deleted != 0}); got != *e {
			t.Errorf("dépense %d : %+v, attendu %+v", id, got, *e)
		}
	}
	all, err := srv.st.Bills("maison", BillFilter{})
	if err != nil {
		t.Fatal(err)
	}
	series, rents := 0, 0
	for _, b := range all {
		if b.What == "Loyer" {
			rents++
		}
		if b.Repeat != "n" {
			series++
		}
	}
	if len(all) != 3*31+rents || rents != 5 || series != 1 {
		t.Errorf("%d dépenses dont %d loyers et %d séries, attendu %d, 5 et 1", len(all), rents, series, 3*31+5)
	}
	// Chaque téléphone finit avec la même chose que le serveur.
	for i, p := range phones {
		p.sync(t, h)
		full := &phone{token: p.token, bills: map[int64]map[string]any{}}
		full.sync(t, h)
		if a, b := fmt.Sprint(p.bills), fmt.Sprint(full.bills); a != b {
			t.Errorf("téléphone %d : sa copie diffère du serveur", i)
		}
	}
	bal, members, err := srv.balances("maison")
	if err != nil {
		t.Fatal(err)
	}
	exact := exactBalances(members, allBills(t, srv, "maison"))
	for id, v := range bal {
		if got, want := balanceCents(v), exactCents(exact[id]); got-want > 1 || want-got > 1 {
			t.Errorf("solde de %d : %d centimes, attendu %d", id, got, want)
		}
	}
}

// Un envoi annoncé et jamais fini n'empêche personne d'écrire. En multipart, le formulaire revient en erreur sans avoir
// lu le corps, et net/http attend celui-ci avant de répondre.
func TestEnvoiEnSuspens(t *testing.T) {
	srv, alice, ms := petiteSetup(t)
	b := Bill{ProjectID: "maison", What: "Pain", Amount: 2, Timestamp: 1700000000, PayerID: ms[0].ID, PaymentMode: "n", Repeat: "n", RepeatFreq: 1}
	if err := srv.st.SaveBill(&b, []int64{ms[0].ID}); err != nil {
		t.Fatal(err)
	}
	web := httptest.NewServer(srv.routes())
	defer web.Close()
	stuck, err := net.Dial("tcp", web.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer stuck.Close()
	fmt.Fprintf(stuck, "POST /p/maison/d/%d HTTP/1.1\r\nHost: x\r\nRemote-User: alice\r\nSec-Fetch-Site: same-origin\r\nContent-Type: multipart/form-data; boundary=x\r\nContent-Length: 100000\r\n\r\n", b.ID)
	time.Sleep(200 * time.Millisecond) // le temps que le serveur la prenne
	done := make(chan struct{})
	go func() {
		defer close(done)
		alice.post("/p/maison/d/"+itoa(b.ID)+"/supprimer", nil)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("une demande en suspens bloque les dépenses")
	}
}

// together lance n gestes au même instant et attend le dernier.
func together(n int, f func(i int)) {
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			f(i)
		}()
	}
	close(start)
	wg.Wait()
}

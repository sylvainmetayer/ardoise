package main

// Exercice de pannes : le vrai programme (main), tué net (SIGKILL) à des moments au hasard pendant qu'un appareil envoie des
// saisies, et des réponses perdues en route. L'appareil fait ce que font l'appli et la file du site : ce qui n'a pas eu de
// réponse est renvoyé à l'identique. À la fin, chaque saisie doit exister une fois et une seule, entière.

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"math/rand"
	"mime/multipart"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// TestServeurDePanne n'est pas un essai : c'est le programme, lancé par TestPannes dans un autre processus pour pouvoir être tué.
func TestServeurDePanne(t *testing.T) {
	db, addr := os.Getenv("ARDOISE_PANNE_DB"), os.Getenv("ARDOISE_PANNE_ADDR")
	if db == "" {
		t.Skip("lancé par TestPannes")
	}
	os.Args = []string{"ardoise", "serve", "-db", db, "-addr", addr, "-web-user-header", "Remote-User"}
	main()
}

type panne struct {
	t        *testing.T
	db, addr string
	cmd      *exec.Cmd
}

func (p *panne) start() {
	p.t.Helper()
	p.cmd = exec.Command(os.Args[0], "-test.run=^TestServeurDePanne$")
	p.cmd.Env = append(os.Environ(), "ARDOISE_PANNE_DB="+p.db, "ARDOISE_PANNE_ADDR="+p.addr)
	if err := p.cmd.Start(); err != nil {
		p.t.Fatal(err)
	}
	for range 400 {
		if res, err := http.Get("http://" + p.addr + "/robots.txt"); err == nil {
			res.Body.Close()
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	p.kill()
	p.t.Fatal("le serveur ne repart pas après une panne")
}

func (p *panne) kill() {
	p.cmd.Process.Kill()
	p.cmd.Wait()
}

// envoi : une demande gardée par l'appareil, rejouée telle quelle jusqu'à sa réponse.
type envoi struct {
	path, ctype string
	header      map[string]string
	body        []byte
	want        int // code de réussite ; pour une création par l'API, 200 dit « déjà créée »
}

// send rend vrai si l'appareil a lu une réussite. lost : la demande part, la réponse se perd.
func (p *panne) send(e envoi, lost bool) bool {
	p.t.Helper()
	req, _ := http.NewRequest("POST", "http://"+p.addr+e.path, bytes.NewReader(e.body))
	req.Header.Set("Content-Type", e.ctype)
	for k, v := range e.header {
		req.Header.Set(k, v)
	}
	conn, err := net.DialTimeout("tcp", p.addr, time.Second)
	if err != nil {
		return false
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(10 * time.Second))
	if err := req.Write(conn); err != nil {
		return false
	}
	res, err := http.ReadResponse(bufio.NewReader(conn), req)
	if err != nil || lost {
		return false
	}
	body, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != e.want && !(e.want == http.StatusCreated && res.StatusCode == http.StatusOK) {
		p.t.Fatalf("%s : réponse %d %.300s", e.path, res.StatusCode, body)
	}
	return true
}

func TestPannes(t *testing.T) {
	if testing.Short() {
		t.Skip("lance un vrai serveur")
	}
	dir := t.TempDir()
	p := &panne{t: t, db: filepath.Join(dir, "ardoise.db")}
	st, err := Open(p.db)
	if err != nil {
		t.Fatal(err)
	}
	token, err := st.NewAppPassword("alice", "test", 1)
	if err != nil {
		t.Fatal(err)
	}
	alice := browser{t, func() http.Handler { s := newServer(st); s.userHeader = "Remote-User"; return s.routes() }(), "alice"}
	alice.post("/projets", url.Values{"name": {"Maison"}})
	alice.post("/p/maison/membres", url.Values{"id": {"0"}, "name": {"Zoé"}, "weight": {"1"}, "activated": {"1"}})
	ms, _ := st.Members("maison", 0)
	a, z := itoa(ms[0].ID), itoa(ms[1].ID)
	st.db.Close()

	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	p.addr = l.Addr().String()
	l.Close()

	web := map[string]string{"Remote-User": "alice"}
	photo := append([]byte("\xff\xd8\xff\xe0"), bytes.Repeat([]byte{7}, 700<<10)...)
	const rounds, form = 24, "application/x-www-form-urlencoded"
	want := map[string]int{} // libellé → nombre de pièces attendues
	batch := func(r int) []envoi {
		n := strconv.Itoa(r)
		idem := func(kind string) string { return fmt.Sprintf("%s-%032d", kind, r) }
		// L'appli, par l'API.
		want["appli "+n] = 0
		out := []envoi{{path: apiV1 + "/projects/maison/bills", ctype: "application/json", want: http.StatusCreated,
			header: map[string]string{"Authorization": "Bearer " + token, "Idempotency-Key": idem("a")},
			body:   []byte(`{"what":"appli ` + n + `","amount":1,"timestamp":1797000000,"payer_id":` + a + `,"ower_ids":[` + a + `,` + z + `]}`)}}
		// La file du site, avec la photo du ticket.
		want["site "+n] = 1
		var buf bytes.Buffer
		mw := multipart.NewWriter(&buf)
		for _, f := range [][2]string{{"amount", "1"}, {"what", "site " + n}, {"payer", a}, {"for", a}, {"for", z}, {"date", "2026-12-10"}, {"idem", idem("b")}, {"as", "alice"}} {
			mw.WriteField(f[0], f[1])
		}
		fw, _ := mw.CreateFormFile("file", "ticket.jpg")
		fw.Write(photo)
		mw.Close()
		out = append(out, envoi{path: "/p/maison/ajouter", ctype: mw.FormDataContentType(), header: web, body: buf.Bytes(), want: http.StatusSeeOther})
		// Le relevé d'Actual, huit opérations d'un coup.
		rel := url.Values{"idem": {idem("c")}, "payer": {a}, "income": {"0"}}
		for i := range 8 {
			what := "relevé " + n + "." + strconv.Itoa(i)
			want[what] = 0
			for k, v := range map[string]string{"what": what, "date": "2026-11-19", "amount": "1.00", "cat": "0", "pick": strconv.Itoa(i)} {
				rel.Add(k, v)
			}
		}
		out = append(out, envoi{path: "/p/maison/actual/ajouter", ctype: form, header: web, body: []byte(rel.Encode()), want: http.StatusSeeOther})
		// « C'est fait » sur la page des soldes : un montant par tour pour le reconnaître.
		return append(out, envoi{path: "/p/maison/rembourser", ctype: form, header: web, want: http.StatusSeeOther,
			body: []byte(url.Values{"idem": {idem("d")}, "from": {z}, "to": {a}, "amount": {strconv.Itoa(100 + r)}}.Encode())})
	}

	rnd := rand.New(rand.NewSource(1))
	p.start()
	defer func() { p.kill() }()
	var queue []envoi
	kills := 0
	for r := range rounds {
		queue = append(queue, batch(r)...)
		stop := time.AfterFunc(time.Duration(rnd.Intn(60))*time.Millisecond, func() { p.cmd.Process.Kill() })
		var left []envoi
		for i, e := range queue {
			if !p.send(e, (r+i)%5 == 0) { // une réponse sur cinq se perd, même quand le serveur tient
				left = append(left, e)
			}
		}
		if !stop.Stop() {
			kills++
			p.cmd.Wait()
			p.start()
		}
		queue = left
	}
	for try := 0; len(queue) > 0; try++ {
		if try == 5 {
			t.Fatalf("%d saisies refusent de partir", len(queue))
		}
		var left []envoi
		for _, e := range queue {
			if !p.send(e, false) {
				left = append(left, e)
			}
		}
		queue = left
	}
	p.kill()

	if st, err = Open(p.db); err != nil {
		t.Fatal(err)
	}
	defer st.db.Close()
	var sane string
	if st.db.QueryRow(`PRAGMA integrity_check`).Scan(&sane); sane != "ok" {
		t.Errorf("base abîmée : %s", sane)
	}
	bills, err := st.Bills("maison", BillFilter{})
	if err != nil {
		t.Fatal(err)
	}
	seen, settled := map[string]int{}, map[float64]int{}
	for _, b := range bills {
		if b.CategoryID == categoryReimburse {
			settled[b.Amount]++
			continue
		}
		seen[b.What]++
		att, err := st.Attachment("maison", b.ID)
		if err != nil {
			t.Fatal(err)
		}
		if (att != nil) != (want[b.What] == 1) {
			t.Errorf("%s : pièce jointe %v", b.What, att != nil)
		} else if att != nil {
			if got, err := os.ReadFile(filepath.Join(st.piecesDir, att.File)); err != nil || !bytes.Equal(got, photo) {
				t.Errorf("%s : la photo est abîmée (%v)", b.What, err)
			}
		}
		if len(b.OwerIDs) != 2 {
			t.Errorf("%s : %d personnes au lieu de 2", b.What, len(b.OwerIDs))
		}
	}
	var lost, twice []string
	for what := range want {
		if seen[what] == 0 {
			lost = append(lost, what)
		} else if seen[what] > 1 {
			twice = append(twice, what)
		}
	}
	for r := range rounds {
		if n := settled[float64(100+r)]; n == 0 {
			lost = append(lost, fmt.Sprintf("remboursement %d", r))
		} else if n > 1 {
			twice = append(twice, fmt.Sprintf("remboursement %d (%d fois)", r, n))
		}
	}
	if len(lost) > 0 {
		t.Errorf("%d saisies perdues : %s", len(lost), strings.Join(lost, ", "))
	}
	if len(twice) > 0 {
		t.Errorf("%d saisies comptées deux fois : %s", len(twice), strings.Join(twice, ", "))
	}
	if kills < rounds/4 {
		t.Errorf("le serveur n'est tombé que %d fois : l'exercice n'éprouve plus rien", kills)
	}
	t.Logf("%d pannes, %d saisies", kills, len(want)+rounds)
}

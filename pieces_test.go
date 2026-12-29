package main

import (
	"bytes"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

var (
	jpegData = append([]byte("\xff\xd8\xff\xe0\x00\x10JFIF\x00"), bytes.Repeat([]byte{1}, 64)...)
	pdfData  = []byte("%PDF-1.7\n1 0 obj\n<< /Type /Catalog >>\nendobj\n%%EOF\n")
	heicData = append([]byte("\x00\x00\x00\x18ftypheic\x00\x00\x00\x00"), bytes.Repeat([]byte{2}, 32)...)
	heifData = append([]byte("\x00\x00\x00\x18ftypmif1\x00\x00\x00\x00"), bytes.Repeat([]byte{2}, 32)...)
)

type pieceEnv struct {
	t        *testing.T
	srv      *server
	h        http.Handler
	alice    browser
	root     string // dossier de la base ; les pièces sont dans root/pieces
	bill     Bill   // une dépense de « maison »
	other    Bill   // une dépense de « autre »
	edit     string // jeton d'un lien de saisie de « maison »
	read     string // jeton d'un lien de lecture de « maison »
	otherTok string // jeton d'un lien de saisie de « autre »
}

func (e pieceEnv) dir() string { return filepath.Join(e.root, "pieces") }

func pieceSetup(t *testing.T) pieceEnv {
	t.Helper()
	srv, alice, ms := petiteSetup(t)
	e := pieceEnv{t: t, srv: srv, h: srv.routes(), alice: alice, root: t.TempDir()}
	srv.st.piecesDir = e.dir()
	alice.post("/projets", url.Values{"name": {"Autre"}})
	mk := func(pid string, payer int64) Bill {
		b := Bill{ProjectID: pid, What: "Pizza", Amount: 10, Timestamp: at("2026-12-05"), PayerID: payer, PaymentMode: "n", Repeat: "n", RepeatFreq: 1, LastChanged: 1}
		if err := srv.st.SaveBill(&b, []int64{payer}); err != nil {
			t.Fatal(err)
		}
		return b
	}
	e.bill = mk("maison", ms[0].ID)
	am, _ := srv.st.Members("autre", 0)
	e.other = mk("autre", am[0].ID)
	for _, l := range []struct {
		pid   string
		level int
		to    *string
	}{{"maison", levelParticipant, &e.edit}, {"maison", levelViewer, &e.read}, {"autre", levelParticipant, &e.otherTok}} {
		if err := srv.st.NewLink(l.pid, "", l.level, nil); err != nil {
			t.Fatal(err)
		}
		links, _ := srv.st.Links(l.pid)
		*l.to = links[len(links)-1].Token
	}
	return e
}

// send poste un fichier multipart (champ « file ») avec le nom et le Content-Type voulus.
func (e pieceEnv) send(path, filename, ctype string, data []byte, headers ...string) *httptest.ResponseRecorder {
	e.t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	hdr := textproto.MIMEHeader{}
	hdr.Set("Content-Disposition", `form-data; name="file"; filename="`+strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(filename)+`"`)
	hdr.Set("Content-Type", ctype)
	fw, _ := mw.CreatePart(hdr)
	fw.Write(data)
	mw.Close()
	req := httptest.NewRequest("POST", path, &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	if !strings.HasPrefix(path, "/i/") {
		req.Header.Set("Remote-User", "alice")
	}
	for i := 0; i+1 < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	return rec
}

func (e pieceEnv) get(path string) *httptest.ResponseRecorder {
	e.t.Helper()
	req := httptest.NewRequest("GET", path, nil)
	if !strings.HasPrefix(path, "/i/") {
		req.Header.Set("Remote-User", "alice")
	}
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	return rec
}

// files : les fichiers du dossier des pièces (vide s'il n'existe pas).
func (e pieceEnv) files() []string {
	e.t.Helper()
	ents, err := os.ReadDir(e.dir())
	if err != nil && !os.IsNotExist(err) {
		e.t.Fatal(err)
	}
	var out []string
	for _, f := range ents {
		out = append(out, f.Name())
	}
	return out
}

func (e pieceEnv) path(b Bill) string { return "/p/" + b.ProjectID + "/d/" + itoa(b.ID) + "/piece" }

func (e pieceEnv) attach(b Bill, name, ctype string, data []byte) {
	e.t.Helper()
	if rec := e.send(e.path(b), name, ctype, data); rec.Code != 303 {
		e.t.Fatalf("envoi de %s : %d %s", name, rec.Code, rec.Body)
	}
}

func TestPieceUploadAndServe(t *testing.T) {
	e := pieceSetup(t)
	rec := e.send(e.path(e.bill), "ticket.png", "image/png", jpegData) // le nom et le type annoncés mentent : le contenu fait foi
	if rec.Code != 303 || rec.Header().Get("Location") != "/p/maison/d/"+itoa(e.bill.ID)+"?ok=attached" {
		t.Fatalf("envoi : %d %s %s", rec.Code, rec.Header().Get("Location"), rec.Body)
	}
	fs := e.files()
	if len(fs) != 1 || strings.Contains(fs[0], "ticket") {
		t.Fatalf("fichiers sur le disque : %v", fs)
	}
	if st, _ := os.Stat(filepath.Join(e.dir(), fs[0])); st.Mode().Perm() != 0o600 {
		t.Errorf("droits du fichier : %v", st.Mode())
	}
	if st, _ := os.Stat(e.dir()); st.Mode().Perm() != 0o700 {
		t.Errorf("droits du dossier : %v", st.Mode())
	}
	a, _ := e.srv.st.Attachment("maison", e.bill.ID)
	if a == nil || a.Name != "ticket.jpg" || a.Mime != "image/jpeg" || a.Size != int64(len(jpegData)) || len(a.SHA256) != 64 {
		t.Fatalf("ligne : %+v", a)
	}

	rec = e.get(e.path(e.bill))
	if rec.Code != 200 || !bytes.Equal(rec.Body.Bytes(), jpegData) {
		t.Fatalf("lecture : %d", rec.Code)
	}
	for k, want := range map[string]string{
		"Content-Type":            "image/jpeg",
		"X-Content-Type-Options":  "nosniff",
		"Content-Disposition":     `inline; filename=ticket.jpg`,
		"Content-Security-Policy": "default-src 'none'; sandbox",
		"Cache-Control":           "private, no-store",
	} {
		if got := rec.Header().Values(k); len(got) != 1 || got[0] != want {
			t.Errorf("%s : %q, attendu %q", k, got, want)
		}
	}

	// Un PDF se télécharge, il ne s'affiche pas dans l'origine du site ; l'extension suit le contenu, pas le nom envoyé.
	e.attach(e.other, "facture.bat", "application/pdf", pdfData)
	rec = e.get(e.path(e.other))
	if rec.Header().Get("Content-Type") != "application/pdf" || rec.Header().Get("Content-Disposition") != "attachment; filename=facture.pdf" {
		t.Errorf("PDF : %v", rec.Header())
	}

	// Page de la dépense, liste, journal, anglais.
	wants(t, e.get("/p/maison/d/"+itoa(e.bill.ID)).Body.String(), "Pièce jointe", "Ouvrir la pièce jointe : ticket.jpg", "("+itoa(int64(len(jpegData)))+" o)", "Remplacer la pièce jointe",
		`href="/p/maison/d/`+itoa(e.bill.ID)+`/piece"`, `enctype="multipart/form-data"`, `accept="image/jpeg,image/png,image/webp,image/heic,image/heif,application/pdf"`)
	wants(t, e.get("/p/maison").Body.String(), "Pizza", "· Pièce jointe")
	wants(t, e.get("/p/maison/journal").Body.String(), "a joint une pièce")
	req := httptest.NewRequest("GET", "/p/maison/d/"+itoa(e.bill.ID), nil)
	req.Header.Set("Remote-User", "alice")
	req.Header.Set("Accept-Language", "en")
	rr := httptest.NewRecorder()
	e.h.ServeHTTP(rr, req)
	wants(t, rr.Body.String(), "Attachment", "Open the attachment: ticket.jpg", "("+itoa(int64(len(jpegData)))+" B)")
	// La liste ne marque que la dépense qui a une pièce.
	e2 := Bill{ProjectID: "maison", What: "Sans", Amount: 1, Timestamp: at("2026-12-06"), PayerID: e.bill.PayerID, PaymentMode: "n", Repeat: "n", RepeatFreq: 1, LastChanged: 1}
	e.srv.st.SaveBill(&e2, []int64{e.bill.PayerID})
	if n := strings.Count(e.get("/p/maison").Body.String(), "· Pièce jointe"); n != 1 {
		t.Errorf("%d marques dans la liste", n)
	}
	// Une dépense sans pièce : 404 en lecture, rien dans la page de saisie.
	if rec := e.get(e.path(e2)); rec.Code != 404 {
		t.Errorf("lecture sans pièce : %d", rec.Code)
	}
	// Le formulaire de création reçoit son fichier (multipart, toujours mis en file hors ligne) ; celui de la pièce d'une dépense non.
	add := e.get("/p/maison/ajouter").Body.String()
	if !strings.Contains(add, `type="file"`) || !strings.Contains(add, "multipart") || !strings.Contains(add, "data-queue") {
		t.Error("la saisie avec pièce manque au formulaire de création")
	}
	if page := e.get("/p/maison/d/" + itoa(e.bill.ID)).Body.String(); strings.Contains(page, "data-queue") {
		t.Error("un formulaire de pièce est intercepté par la file hors ligne")
	}
}

func TestPieceRefusedTypes(t *testing.T) {
	e := pieceSetup(t)
	exe := append([]byte("MZ\x90\x00\x03"), bytes.Repeat([]byte{0}, 100)...)
	for name, c := range map[string]struct {
		file, ctype string
		data        []byte
	}{
		"html":       {"a.html", "text/html", []byte("<!doctype html><script>alert(1)</script>")},
		"html jpg":   {"a.jpg", "image/jpeg", []byte("<html><body><script>alert(1)</script>")},
		"svg":        {"a.svg", "image/svg+xml", []byte(`<svg xmlns="http://www.w3.org/2000/svg" onload="alert(1)"/>`)},
		"svg jpg":    {"a.jpg", "image/jpeg", []byte(`<?xml version="1.0"?><svg xmlns="http://www.w3.org/2000/svg"/>`)},
		"exe jpg":    {"photo.jpg", "image/jpeg", exe},
		"gif":        {"a.gif", "image/gif", []byte("GIF89a\x01\x00\x01\x00")},
		"mp4":        {"a.mp4", "video/mp4", []byte("\x00\x00\x00\x18ftypmp42\x00\x00\x00\x00")},
		"vide":       {"a.jpg", "image/jpeg", nil},
		"pdf tardif": {"a.pdf", "application/pdf", append([]byte("junk"), pdfData...)},
	} {
		rec := e.send(e.path(e.bill), c.file, c.ctype, c.data)
		if rec.Code != http.StatusUnsupportedMediaType {
			t.Errorf("%s : code %d", name, rec.Code)
		}
		wants(t, rec.Body.String(), "Ce type de fichier n’est pas accepté", `aria-describedby="piece-hint piece-help"`, `aria-invalid="true"`)
	}
	if a, _ := e.srv.st.Attachment("maison", e.bill.ID); a != nil || len(e.files()) != 0 {
		t.Errorf("quelque chose a été gardé : %v %v", a, e.files())
	}
	// Pas de champ « file » du tout.
	req := httptest.NewRequest("POST", e.path(e.bill), strings.NewReader("x=1"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Remote-User", "alice")
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnprocessableEntity {
		t.Errorf("sans fichier : %d", rec.Code)
	}
}

func TestPieceTooBigWritesNothing(t *testing.T) {
	e := pieceSetup(t)
	big := append(append([]byte(nil), jpegData...), make([]byte, pieceMax)...) // un octet de plus que la limite, en réalité bien plus
	big = big[:pieceMax+1]
	rec := e.send(e.path(e.bill), "gros.jpg", "image/jpeg", big)
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("fichier d'un octet de trop : %d", rec.Code)
	}
	wants(t, rec.Body.String(), "Ce fichier dépasse la taille permise (10 Mo).")
	huge := append(append([]byte(nil), jpegData...), make([]byte, pieceMax+pieceSlack+10)...)
	if rec := e.send(e.path(e.bill), "enorme.jpg", "image/jpeg", huge); rec.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("corps trop gros : %d", rec.Code)
	}
	if a, _ := e.srv.st.Attachment("maison", e.bill.ID); a != nil || len(e.files()) != 0 {
		t.Errorf("quelque chose a été écrit : %v %v", a, e.files())
	}
	// Pile à la limite : accepté.
	ok := append(append([]byte(nil), jpegData...), make([]byte, pieceMax-len(jpegData))...)
	if rec := e.send(e.path(e.bill), "pile.jpg", "image/jpeg", ok); rec.Code != 303 {
		t.Errorf("10 Mo pile : %d", rec.Code)
	}
}

func TestPieceHeic(t *testing.T) {
	e := pieceSetup(t)
	e.attach(e.bill, "IMG_0001.HEIC", "application/octet-stream", heicData)
	if a, _ := e.srv.st.Attachment("maison", e.bill.ID); a == nil || a.Mime != "image/heic" || a.Name != "IMG_0001.heic" {
		t.Errorf("heic : %+v", a)
	}
	if rec := e.get(e.path(e.bill)); rec.Header().Get("Content-Type") != "image/heic" || !strings.HasPrefix(rec.Header().Get("Content-Disposition"), "inline") {
		t.Errorf("lecture heic : %v", rec.Header())
	}
	e.attach(e.bill, "x.heif", "image/heif", heifData)
	if a, _ := e.srv.st.Attachment("maison", e.bill.ID); a.Mime != "image/heif" {
		t.Errorf("heif : %+v", a)
	}
	for typ, data := range map[string][]byte{"image/webp": []byte("RIFF\x24\x00\x00\x00WEBPVP8 \x18\x00\x00\x00"), "image/png": []byte("\x89PNG\r\n\x1a\n\x00\x00")} {
		if got, _ := sniffPiece(data); got != typ {
			t.Errorf("%s reconnu comme %q", typ, got)
		}
	}
}

func TestPieceReplaceAndRemove(t *testing.T) {
	e := pieceSetup(t)
	e.attach(e.bill, "a.jpg", "image/jpeg", jpegData)
	first := e.files()
	e.attach(e.bill, "b.pdf", "application/pdf", pdfData)
	second := e.files()
	if len(first) != 1 || len(second) != 1 || first[0] == second[0] {
		t.Fatalf("remplacement : %v puis %v", first, second)
	}
	if a, _ := e.srv.st.Attachment("maison", e.bill.ID); a.Name != "b.pdf" || a.Mime != "application/pdf" {
		t.Errorf("ligne : %+v", a)
	}
	// Retrait : la ligne et le fichier partent, la lecture répond 404.
	rec := e.alice.do("POST", e.path(e.bill)+"/supprimer", nil)
	if rec.Code != 303 || !strings.HasSuffix(rec.Header().Get("Location"), "?ok=detached") {
		t.Fatalf("retrait : %d %s", rec.Code, rec.Header().Get("Location"))
	}
	if a, _ := e.srv.st.Attachment("maison", e.bill.ID); a != nil || len(e.files()) != 0 {
		t.Errorf("reste : %v %v", a, e.files())
	}
	if rec := e.get(e.path(e.bill)); rec.Code != 404 {
		t.Errorf("lecture après retrait : %d", rec.Code)
	}
	// Retirer deux fois ne casse rien et n'écrit qu'une ligne de journal.
	e.alice.do("POST", e.path(e.bill)+"/supprimer", nil)
	j := e.get("/p/maison/journal").Body.String()
	if strings.Count(j, "a retiré la pièce") != 1 || strings.Count(j, "a joint une pièce") != 2 {
		t.Errorf("journal : %s", j)
	}
	wants(t, e.get("/p/maison/d/"+itoa(e.bill.ID)+"?ok=detached").Body.String(), "Pièce jointe retirée.", "Joindre une photo ou un PDF")
}

func TestPieceGuests(t *testing.T) {
	e := pieceSetup(t)
	e.attach(e.bill, "a.jpg", "image/jpeg", jpegData)
	e.attach(e.other, "b.jpg", "image/jpeg", jpegData)
	pb, ob := "/d/"+itoa(e.bill.ID)+"/piece", "/d/"+itoa(e.other.ID)+"/piece"
	// Un lien de lecture lit, ne joint ni ne retire.
	if rec := e.get("/i/" + e.read + pb); rec.Code != 200 || rec.Header().Get("Content-Security-Policy") != "default-src 'none'; sandbox" {
		t.Errorf("lecture par lien : %d", rec.Code)
	}
	if rec := e.send("/i/"+e.read+pb, "x.jpg", "image/jpeg", jpegData); rec.Code != 403 {
		t.Errorf("envoi par lien de lecture : %d", rec.Code)
	}
	if rec := e.send("/i/"+e.read+pb+"/supprimer", "x.jpg", "image/jpeg", jpegData); rec.Code != 403 {
		t.Errorf("retrait par lien de lecture : %d", rec.Code)
	}
	if page := e.get("/i/" + e.read + "/d/" + itoa(e.bill.ID)).Body.String(); strings.Contains(page, `type="file"`) || !strings.Contains(page, "Ouvrir la pièce jointe") {
		t.Error("le lien de lecture voit un formulaire d'envoi, ou pas la pièce")
	}
	if len(e.files()) != 2 {
		t.Errorf("fichiers : %v", e.files())
	}
	// Un lien de saisie joint, sans pouvoir détruire une pièce déjà là : retirer ou remplacer est sans retour.
	e2 := Bill{ProjectID: "maison", What: "Café", Amount: 2, Timestamp: at("2026-12-06"), PayerID: e.bill.PayerID, PaymentMode: "n", Repeat: "n", RepeatFreq: 1, LastChanged: 1}
	e.srv.st.SaveBill(&e2, []int64{e.bill.PayerID})
	p2 := "/i/" + e.edit + "/d/" + itoa(e2.ID) + "/piece"
	if rec := e.send(p2, "g.jpg", "image/jpeg", jpegData); rec.Code != 303 || !strings.HasPrefix(rec.Header().Get("Location"), "/i/"+e.edit+"/d/") {
		t.Errorf("envoi par invité : %d %s", rec.Code, rec.Header().Get("Location"))
	}
	if rec := e.get(p2); rec.Code != 200 || rec.Header().Get("Referrer-Policy") != "no-referrer" {
		t.Errorf("lecture : %d", rec.Code)
	}
	wants(t, e.get("/p/maison/journal").Body.String(), "invité")
	if page := e.get("/i/" + e.edit + "/d/" + itoa(e2.ID)).Body.String(); strings.Contains(page, `type="file"`) || strings.Contains(page, "/piece/supprimer") {
		t.Error("le lien de saisie propose de remplacer ou de retirer la pièce")
	}
	if rec := e.send(p2, "h.jpg", "image/jpeg", jpegData); rec.Code != 403 {
		t.Errorf("remplacement par invité : %d", rec.Code)
	}
	if rec := e.send(p2+"/supprimer", "h.jpg", "image/jpeg", jpegData); rec.Code != 403 {
		t.Errorf("retrait par invité : %d", rec.Code)
	}
	for _, method := range []string{"PUT", "DELETE"} {
		req := httptest.NewRequest(method, apiV1+"/projects/maison/bills/"+itoa(e2.ID)+"/attachment?name=h.jpg", bytes.NewReader(jpegData))
		req.Header.Set("Authorization", "Bearer "+e.edit)
		rec := httptest.NewRecorder()
		e.h.ServeHTTP(rec, req)
		if rec.Code != 403 {
			t.Errorf("%s par l'API, invité : %d", method, rec.Code)
		}
	}
	if a, _ := e.srv.st.Attachment("maison", e2.ID); a == nil || a.Name != "g.jpg" {
		t.Errorf("la pièce a changé : %+v", a)
	}
	// Un invité ne sort pas de son projet : ni la pièce d'une dépense d'un autre projet, ni un envoi.
	for _, p := range []string{"/i/" + e.edit + ob, "/i/" + e.otherTok + pb, "/p/maison" + ob, "/p/autre" + pb} {
		if rec := e.get(p); rec.Code != 404 {
			t.Errorf("GET %s : %d", p, rec.Code)
		}
	}
	for _, p := range []string{"/i/" + e.edit + ob, "/i/" + e.otherTok + pb, "/p/maison" + ob} {
		if rec := e.send(p, "x.pdf", "application/pdf", pdfData); rec.Code != 404 {
			t.Errorf("POST %s : %d", p, rec.Code)
		}
		if rec := e.send(p+"/supprimer", "x.pdf", "application/pdf", pdfData); rec.Code != 404 {
			t.Errorf("POST %s/supprimer : %d", p, rec.Code)
		}
	}
	if a, _ := e.srv.st.Attachment("autre", e.other.ID); a == nil || a.Name != "b.jpg" {
		t.Errorf("la pièce de l'autre projet a changé : %+v", a)
	}
	// Identifiant illisible ou inconnu.
	for _, id := range []string{"abc", "99999", "-1"} {
		if rec := e.get("/p/maison/d/" + id + "/piece"); rec.Code != 404 {
			t.Errorf("identifiant %s : %d", id, rec.Code)
		}
	}
	// Un compte sans accès au projet ne lit rien.
	req := httptest.NewRequest("GET", "/p/maison"+pb, nil)
	req.Header.Set("Remote-User", "mallory")
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	if rec.Code != 404 {
		t.Errorf("compte étranger : %d", rec.Code)
	}
}

func TestPieceHostileNames(t *testing.T) {
	e := pieceSetup(t)
	for _, name := range []string{"../../x.jpg", `..\..\x.jpg`, "a\x01b\"c.jpg", "a‮gpj.exe", "/etc/passwd", "..", ".", strings.Repeat("é", 500) + ".jpg", "x\r\nSet-Cookie: a=b.jpg"} {
		rec := e.send(e.path(e.bill), name, "image/jpeg", jpegData)
		if rec.Code != 303 && rec.Code != 422 { // un nom que le serveur HTTP refuse de lire est refusé : pas d'effet non plus
			t.Errorf("%q : code %d", name, rec.Code)
			continue
		}
		rec = e.get(e.path(e.bill))
		if rec.Code != 200 {
			continue
		}
		disp := rec.Header().Get("Content-Disposition")
		if strings.ContainsAny(disp, "\r\n") || rec.Header().Get("Set-Cookie") != "" || strings.Contains(disp, "..") || strings.Contains(disp, "/") {
			t.Errorf("%q : en-têtes %v", name, rec.Header())
		}
		a, _ := e.srv.st.Attachment("maison", e.bill.ID)
		if strings.ContainsAny(a.Name, "/\\\"\r\n\x01‮") || !strings.HasSuffix(a.Name, ".jpg") || len([]rune(a.Name)) > 90 {
			t.Errorf("%q gardé tel quel : %q", name, a.Name)
		}
	}
	// Rien n'a été écrit hors du dossier des pièces, et rien dedans ne porte un nom envoyé.
	ents, _ := os.ReadDir(e.root)
	if len(ents) != 1 || ents[0].Name() != "pieces" {
		t.Errorf("le dossier de la base contient %v", ents)
	}
	for _, f := range e.files() {
		if len(f) != 32 || strings.Trim(f, "0123456789abcdef") != "" {
			t.Errorf("nom de fichier non choisi par le serveur : %q", f)
		}
	}
	for in, want := range map[string]string{"../../x": "x.jpg", "a\r\nb": "a__b.jpg", `"q"`: "q.jpg", "": "piece.jpg", "...": "piece.jpg", "facture.final.exe": "facture.final.jpg"} {
		if got := pieceName(in, ".jpg"); got != want {
			t.Errorf("pieceName(%q) = %q, attendu %q", in, got, want)
		}
	}
}

func TestPieceTrashAndDeletion(t *testing.T) {
	e := pieceSetup(t)
	e.attach(e.bill, "a.jpg", "image/jpeg", jpegData)
	bp := "/p/maison/d/" + itoa(e.bill.ID)
	// La corbeille garde la pièce ; la restauration la retrouve.
	e.alice.post(bp+"/supprimer", nil)
	if len(e.files()) != 1 {
		t.Fatal("la corbeille a perdu le fichier")
	}
	if rec := e.get(e.path(e.bill)); rec.Code != 404 {
		t.Errorf("pièce d'une dépense à la corbeille : %d", rec.Code)
	}
	e.alice.post("/p/maison/corbeille/"+itoa(e.bill.ID)+"/restaurer", nil)
	if rec := e.get(e.path(e.bill)); rec.Code != 200 {
		t.Errorf("après restauration : %d", rec.Code)
	}
	// Suppression pour de bon.
	e.alice.post(bp+"/supprimer", nil)
	e.alice.post("/p/maison/corbeille/"+itoa(e.bill.ID)+"/supprimer", nil)
	if len(e.files()) != 0 || e.count("attachments") != 0 {
		t.Errorf("après suppression définitive : %v, %d lignes", e.files(), e.count("attachments"))
	}
	// Vidage de la corbeille : seule la pièce des dépenses de la corbeille part.
	keep := Bill{ProjectID: "maison", What: "Garde", Amount: 2, Timestamp: at("2026-12-06"), PayerID: e.bill.PayerID, PaymentMode: "n", Repeat: "n", RepeatFreq: 1, LastChanged: 1}
	trash := keep
	trash.What, trash.Deleted = "Poubelle", 1
	e.srv.st.SaveBill(&keep, []int64{e.bill.PayerID})
	e.srv.st.SaveBill(&trash, []int64{e.bill.PayerID})
	e.attach(keep, "k.pdf", "application/pdf", pdfData)
	if rec := e.send(e.path(trash), "t.pdf", "application/pdf", pdfData); rec.Code != 404 {
		t.Errorf("envoi sur une dépense à la corbeille : %d", rec.Code)
	}
	e.srv.st.SetAttachment(&Attachment{ProjectID: "maison", BillID: trash.ID, Name: "t.pdf", Mime: "application/pdf", File: mustWrite(t, e.srv.st)})
	if len(e.files()) != 2 {
		t.Fatalf("fichiers : %v", e.files())
	}
	e.alice.post("/p/maison/corbeille/vider", nil)
	if len(e.files()) != 1 || e.count("attachments") != 1 {
		t.Errorf("après vidage : %v, %d lignes", e.files(), e.count("attachments"))
	}
	// Suppression du projet.
	e.attach(e.other, "o.jpg", "image/jpeg", jpegData)
	if err := e.srv.st.DeleteProject("maison"); err != nil {
		t.Fatal(err)
	}
	if len(e.files()) != 1 || e.count("attachments") != 1 {
		t.Errorf("après suppression du projet : %v, %d lignes", e.files(), e.count("attachments"))
	}
	e.srv.st.DeleteProject("autre")
	if len(e.files()) != 0 || e.count("attachments") != 0 {
		t.Errorf("après suppression du second projet : %v, %d lignes", e.files(), e.count("attachments"))
	}
}

func mustWrite(t *testing.T, st *Store) string {
	t.Helper()
	f, err := st.writePiece(pdfData)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func (e pieceEnv) count(table string) (n int) {
	e.t.Helper()
	if err := e.srv.st.db.QueryRow(`SELECT COUNT(*) FROM ` + table).Scan(&n); err != nil {
		e.t.Fatal(err)
	}
	return n
}

func TestPieceFollowsMovedBill(t *testing.T) {
	e := pieceSetup(t)
	e.alice.post("/projets", url.Values{"name": {"Vacances"}})
	e.attach(e.bill, "a.jpg", "image/jpeg", jpegData)
	rec := e.alice.do("POST", "/p/maison/d/"+itoa(e.bill.ID)+"/deplacer", url.Values{"to": {"vacances"}})
	if rec.Code != 303 {
		t.Fatalf("déplacement : %d %s", rec.Code, rec.Body)
	}
	moved := allBills(t, e.srv, "vacances")
	if len(moved) != 1 {
		t.Fatalf("%d dépenses dans vacances", len(moved))
	}
	if a, _ := e.srv.st.Attachment("maison", e.bill.ID); a != nil {
		t.Error("la pièce est restée dans l'ancien projet")
	}
	if a, _ := e.srv.st.Attachment("vacances", moved[0].ID); a == nil || a.Name != "a.jpg" || len(e.files()) != 1 {
		t.Fatalf("la pièce n'a pas suivi : %+v %v", a, e.files())
	}
	if rec := e.get("/p/vacances/d/" + itoa(moved[0].ID) + "/piece"); rec.Code != 200 || !bytes.Equal(rec.Body.Bytes(), jpegData) {
		t.Errorf("lecture après déplacement : %d", rec.Code)
	}
	// Dupliquer ne copie pas la pièce.
	e.attach(moved[0], "a.jpg", "image/jpeg", jpegData)
	if page := e.get("/p/vacances/ajouter?de=" + itoa(moved[0].ID)).Body.String(); strings.Contains(page, "piece") {
		t.Error("le formulaire de duplication parle d'une pièce")
	}
}

func TestPieceCrossOriginRefused(t *testing.T) {
	e := pieceSetup(t)
	for _, p := range []string{e.path(e.bill), "/i/" + e.edit + "/d/" + itoa(e.bill.ID) + "/piece", e.path(e.bill) + "/supprimer"} {
		if rec := e.send(p, "a.jpg", "image/jpeg", jpegData, "Sec-Fetch-Site", "cross-site"); rec.Code != 403 {
			t.Errorf("POST cross-origin %s : %d", p, rec.Code)
		}
	}
	if len(e.files()) != 0 {
		t.Errorf("fichiers : %v", e.files())
	}
	// Même origine : accepté.
	if rec := e.send(e.path(e.bill), "a.jpg", "image/jpeg", jpegData, "Sec-Fetch-Site", "same-origin"); rec.Code != 303 {
		t.Errorf("même origine : %d", rec.Code)
	}
}

func TestPieceMessagesTranslated(t *testing.T) {
	src, _ := os.ReadFile("pieces.go")
	for _, m := range regexp.MustCompile(`(?:refuse\([^")]*|return http\.Status\w+, |errorPage\([^")]*"[^"]*", )"((?:[^"\\]|\\.)*)"`).FindAllStringSubmatch(string(src), -1) {
		if _, ok := en[m[1]]; !ok {
			t.Errorf("pas de traduction anglaise pour %q", m[1])
		}
	}
	for _, s := range []string{"Pièce introuvable", "Cette dépense n’a pas de pièce jointe.", "Dépense introuvable"} {
		if _, ok := en[s]; !ok {
			t.Errorf("pas de traduction anglaise pour %q", s)
		}
	}
}

// Projet qui interdit la suppression : une pièce se joint, mais ne se remplace ni ne se retire.
// Et la place d'un projet est bornée : un lien d'invité ne remplit pas le disque de la base.
func TestPieceDeletionDisabledAndQuota(t *testing.T) {
	e := pieceSetup(t)
	second := Bill{ProjectID: "maison", What: "Autre", Amount: 1, Timestamp: at("2026-12-05"), PayerID: e.bill.PayerID, PaymentMode: "n", Repeat: "n", RepeatFreq: 1, LastChanged: 1}
	if err := e.srv.st.SaveBill(&second, []int64{e.bill.PayerID}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.srv.st.SetAttachment(&Attachment{ProjectID: "maison", BillID: second.ID, Name: "gros.pdf", Mime: "application/pdf", Size: pieceQuota - 5, File: "0123"}); err != nil {
		t.Fatal(err)
	}
	if rec := e.send(e.path(e.bill), "a.jpg", "image/jpeg", jpegData); rec.Code != 413 || len(e.files()) != 0 {
		t.Fatalf("quota dépassé : code %d, %d fichiers", rec.Code, len(e.files()))
	}
	e.srv.st.DropAttachment("maison", second.ID)

	p, _ := e.srv.st.Project("maison")
	p.DeletionDisabled = true
	e.srv.st.SaveProject(&p, false)
	e.attach(e.bill, "a.jpg", "image/jpeg", jpegData)
	if rec := e.send(e.path(e.bill), "b.pdf", "application/pdf", pdfData); rec.Code != 403 {
		t.Errorf("remplacement avec suppression désactivée : %d", rec.Code)
	}
	if rec := e.alice.do("POST", e.path(e.bill)+"/supprimer", nil); rec.Code != 403 {
		t.Errorf("retrait avec suppression désactivée : %d", rec.Code)
	}
	if a, _ := e.srv.st.Attachment("maison", e.bill.ID); a == nil || a.Name != "a.jpg" || len(e.files()) != 1 {
		t.Errorf("la pièce d'origine devait rester : %+v, %v", a, e.files())
	}
	if page := e.alice.do("GET", "/p/maison/d/"+itoa(e.bill.ID), nil).Body.String(); strings.Contains(page, "/piece/supprimer") || strings.Contains(page, `enctype="multipart/form-data"`) {
		t.Error("la page propose encore de remplacer ou de retirer la pièce")
	}
}

// Au démarrage : un fichier sans ligne part, la pièce d'une dépense reste ; une ligne sans fichier le dit.
func TestPieceSweepAndLostFile(t *testing.T) {
	e := pieceSetup(t)
	e.attach(e.bill, "a.jpg", "image/jpeg", jpegData)
	kept := e.files()
	old := time.Now().Add(-2 * time.Hour)
	for _, n := range []string{"orphelin", ".envoi-123"} {
		os.WriteFile(filepath.Join(e.dir(), n), []byte("x"), 0o600)
		os.Chtimes(filepath.Join(e.dir(), n), old, old)
	}
	os.WriteFile(filepath.Join(e.dir(), "recent"), []byte("x"), 0o600) // un envoi peut-être en cours ailleurs : il reste
	e.srv.st.sweepPieces()
	e.srv.st.sweepPieces() // le dossier orphelins n'est pas balayé à son tour
	if _, err := os.Stat(filepath.Join(e.dir(), "orphelins", "orphelin")); err != nil {
		t.Errorf("l'orphelin devait être rangé, pas supprimé : %v", err)
	}
	if got := e.files(); len(got) != 3 || !slices.Contains(got, kept[0]) || !slices.Contains(got, "recent") {
		t.Fatalf("après balayage : %v", got)
	}
	os.Remove(filepath.Join(e.dir(), "recent"))
	os.Remove(filepath.Join(e.dir(), kept[0]))
	rec := e.get(e.path(e.bill))
	if rec.Code != 404 || !strings.Contains(rec.Body.String(), "introuvable sur le serveur") {
		t.Errorf("fichier perdu : %d", rec.Code)
	}
}

// create poste une nouvelle dépense en multipart, avec ou sans fichier (data nil : champ de fichier vide, comme un navigateur).
func (e pieceEnv) create(path string, fields url.Values, data []byte) *httptest.ResponseRecorder {
	e.t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	for k, vs := range fields {
		for _, v := range vs {
			mw.WriteField(k, v)
		}
	}
	hdr := textproto.MIMEHeader{}
	name := ""
	if data != nil {
		name = "ticket.jpg"
	}
	hdr.Set("Content-Disposition", `form-data; name="file"; filename="`+name+`"`)
	hdr.Set("Content-Type", "application/octet-stream")
	fw, _ := mw.CreatePart(hdr)
	fw.Write(data)
	mw.Close()
	req := httptest.NewRequest("POST", path, &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	if !strings.HasPrefix(path, "/i/") {
		req.Header.Set("Remote-User", "alice")
	}
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	return rec
}

func TestPieceAtCreation(t *testing.T) {
	e := pieceSetup(t)
	ms, _ := e.srv.st.Members("maison", 0)
	var zoe, yann Member
	for _, m := range ms {
		switch m.Name {
		case "Zoé":
			zoe = m
		case "Yann":
			yann = m
		}
	}
	form := func(idem string, extra url.Values) url.Values {
		v := url.Values{"amount": {"20"}, "what": {"Courses"}, "payer": {itoa(zoe.ID)}, "for": {itoa(zoe.ID), itoa(yann.ID)},
			"date": {"2026-12-05"}, "idem": {idem}}
		for k, x := range extra {
			v[k] = x
		}
		return v
	}
	count := func() int { return len(allBills(t, e.srv, "maison")) }
	before := count() // la dépense de pieceSetup

	// Un fichier refusé : rien n'est créé, la saisie revient avec l'erreur reliée au champ, et la clé n'est pas réservée.
	idem := "aaaaaaaaaaaaaaaaaaaaaaaa"
	rec := e.create("/p/maison/ajouter", form(idem, nil), []byte("<html>pas une photo</html>"))
	if rec.Code != http.StatusUnsupportedMediaType || count() != before {
		t.Fatalf("type refusé : %d, %d dépenses", rec.Code, count())
	}
	for _, want := range []string{`value="Courses"`, `aria-invalid="true"`, `id="file-help"`, "Ce type de fichier n’est pas accepté"} {
		if !strings.Contains(rec.Body.String(), want) {
			t.Errorf("page refusée sans %q", want)
		}
	}
	if len(e.files()) != 0 {
		t.Errorf("fichiers écrits malgré le refus : %v", e.files())
	}
	// Une autre erreur : le fichier est à rechoisir, et le message n'est pas caché dans le bloc replié.
	rec = e.create("/p/maison/ajouter", form(idem, url.Values{"amount": {""}}), jpegData)
	if body := rec.Body.String(); rec.Code != 422 || !strings.Contains(body, "choisis-le de nouveau") || !strings.Contains(body, `<details class="more" open>`) {
		t.Errorf("montant oublié avec un fichier : %d %s", rec.Code, body)
	}
	// La même saisie, avec un bon fichier, passe : le refus n'a pas pris la clé d'idempotence.
	if rec = e.create("/p/maison/ajouter", form(idem, nil), jpegData); rec.Code != 303 || rec.Header().Get("Location") != "/p/maison?ok=added" {
		t.Fatalf("envoi corrigé : %d %s %s", rec.Code, rec.Header().Get("Location"), rec.Body)
	}
	if count() != before+1 || len(e.files()) != 1 {
		t.Fatalf("après envoi : %d dépenses, fichiers %v", count(), e.files())
	}
	// Rejouée, elle ne crée rien de plus.
	if rec = e.create("/p/maison/ajouter", form(idem, nil), jpegData); rec.Code != 303 || count() != before+1 || len(e.files()) != 1 {
		t.Errorf("rejeu : %d, %d dépenses, fichiers %v", rec.Code, count(), e.files())
	}
	// Montants à la main : deux dépenses, une copie de la pièce chacune.
	rec = e.create("/p/maison/ajouter", form("bbbbbbbbbbbbbbbbbbbbbbbb", url.Values{"split": {"montants"}, "part-" + itoa(zoe.ID): {"12"}, "part-" + itoa(yann.ID): {"8"}}), pdfData)
	if rec.Code != 303 || count() != before+3 || len(e.files()) != 3 {
		t.Fatalf("répartition : %d, %d dépenses, fichiers %v", rec.Code, count(), e.files())
	}
	// Sans fichier (champ vide) : une dépense sans pièce.
	if rec = e.create("/p/maison/ajouter", form("cccccccccccccccccccccccc", nil), nil); rec.Code != 303 || len(e.files()) != 3 {
		t.Errorf("sans fichier : %d, fichiers %v", rec.Code, e.files())
	}
	// Trop gros pour la place du projet, compté pour toutes les copies : rien n'est créé.
	n := count()
	if err := e.srv.st.writeAttachmentRow(e.bill, pieceQuota-int64(len(jpegData))-1); err != nil {
		t.Fatal(err)
	}
	rec = e.create("/p/maison/ajouter", form("dddddddddddddddddddddddd", url.Values{"split": {"montants"}, "part-" + itoa(zoe.ID): {"12"}, "part-" + itoa(yann.ID): {"8"}}), jpegData)
	if rec.Code != http.StatusRequestEntityTooLarge || count() != n || !strings.Contains(rec.Body.String(), "500 Mo") {
		t.Errorf("quota : %d, %d dépenses", rec.Code, count())
	}
	// Un invité qui peut saisir joint aussi sa pièce.
	if rec = e.create("/i/"+e.edit+"/ajouter", form("eeeeeeeeeeeeeeeeeeeeeeee", nil), nil); rec.Code != 303 {
		t.Errorf("invité sans fichier : %d", rec.Code)
	}
	// Démonstration : refusé, rien n'est créé.
	e.srv.demo = true
	n = count()
	if rec = e.create("/p/maison/ajouter", form("ffffffffffffffffffffffff", nil), jpegData); rec.Code != http.StatusForbidden || count() != n {
		t.Errorf("démonstration : %d, %d dépenses", rec.Code, count())
	}
}

// writeAttachmentRow : une ligne de pièce d'une taille donnée, sans fichier, pour approcher le plafond du projet.
func (s *Store) writeAttachmentRow(b Bill, size int64) error {
	_, err := s.SetAttachment(&Attachment{ProjectID: b.ProjectID, BillID: b.ID, Name: "x.pdf", Mime: "application/pdf", Size: size, File: "x"})
	return err
}

package main

// Pièce jointe d'une dépense (une photo ou un PDF), visible de qui voit la dépense, modifiable de qui peut la saisir.
// Les pages d'invité reçoivent donc des fichiers d'inconnus munis d'un lien : le type se juge sur le contenu, le nom
// sur le disque est choisi par le serveur, et le fichier n'est jamais servi comme une page du site.

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"mime"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode"
)

const (
	pieceMax    = 10 << 20  // taille d'un fichier
	pieceSlack  = 1 << 20   // marge du corps multipart autour du fichier
	pieceQuota  = 500 << 20 // total des pièces d'un projet : un lien d'invité ne remplit pas le disque de la base
	pieceSuffix = "/d/{bid}/piece"
	pieceAccept = "image/jpeg,image/png,image/webp,image/heic,image/heif,application/pdf"
)

type Attachment struct {
	ProjectID string
	BillID    int64
	Name      string // nom d'origine nettoyé, avec l'extension du type détecté : affichage et téléchargement seulement
	Mime      string
	Size      int64
	SHA256    string
	Ts        int64
	File      string // nom du fichier dans le dossier des pièces, choisi par le serveur
}

// Attachment rend la pièce de la dépense, ou nil.
func (s *Store) Attachment(projectID string, billID int64) (*Attachment, error) {
	var a Attachment
	err := s.db.QueryRow(`SELECT project_id, bill_id, name, mime, size, sha256, ts, file FROM attachments WHERE project_id=? AND bill_id=?`,
		projectID, billID).Scan(&a.ProjectID, &a.BillID, &a.Name, &a.Mime, &a.Size, &a.SHA256, &a.Ts, &a.File)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return &a, err
}

// AttachedBills : les dépenses du projet qui ont une pièce, en une seule requête pour la liste.
func (s *Store) AttachedBills(projectID string) (map[int64]bool, error) {
	rows, err := s.db.Query(`SELECT bill_id FROM attachments WHERE project_id=?`, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]bool{}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out[id] = true
	}
	return out, rows.Err()
}

// PiecesSize : la place prise par les pièces du projet, sans compter celle de la dépense (elle va être remplacée).
func (s *Store) PiecesSize(projectID string, exceptBill int64) (int64, error) {
	var n int64
	err := s.db.QueryRow(`SELECT COALESCE(SUM(size),0) FROM attachments WHERE project_id=? AND bill_id<>?`, projectID, exceptBill).Scan(&n)
	return n, err
}

// SetAttachment enregistre la pièce (le fichier est déjà écrit) et rend le fichier remplacé, à supprimer ensuite.
// La dépense doit exister dans ce projet : sinon errNotFound, et l'appelant retire son fichier.
func (s *Store) SetAttachment(a *Attachment) (string, error) {
	old := s.pieceFiles(`SELECT file FROM attachments WHERE project_id=? AND bill_id=?`, a.ProjectID, a.BillID)
	if n, err := setAttachment(s.db, a); err != nil {
		return "", err
	} else if n != 1 {
		return "", errNotFound
	}
	if len(old) == 1 {
		return old[0], nil
	}
	return "", nil
}

// setAttachment écrit la ligne de la pièce, seule ou dans la transaction de sa dépense. 0 : la dépense n'est pas dans ce projet.
func setAttachment(db interface {
	Exec(string, ...any) (sql.Result, error)
}, a *Attachment) (int64, error) {
	res, err := db.Exec(`INSERT OR REPLACE INTO attachments(project_id, bill_id, name, mime, size, sha256, ts, file)
		SELECT ?,?,?,?,?,?,?,? WHERE EXISTS (SELECT 1 FROM bills WHERE id=? AND project_id=?)`,
		a.ProjectID, a.BillID, a.Name, a.Mime, a.Size, a.SHA256, a.Ts, a.File, a.BillID, a.ProjectID)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// DropAttachment retire la ligne et rend le fichier à supprimer ensuite ("" : il n'y avait pas de pièce).
func (s *Store) DropAttachment(projectID string, billID int64) (string, error) {
	old := s.pieceFiles(`SELECT file FROM attachments WHERE project_id=? AND bill_id=?`, projectID, billID)
	if _, err := s.db.Exec(`DELETE FROM attachments WHERE project_id=? AND bill_id=?`, projectID, billID); err != nil {
		return "", err
	}
	if len(old) == 1 {
		return old[0], nil
	}
	return "", nil
}

// pieceFiles lit des noms de fichiers ; jamais appelé pendant une transaction (une seule connexion).
func (s *Store) pieceFiles(query string, args ...any) []string {
	rows, err := s.db.Query(query, args...)
	if err != nil {
		log.Printf("pièces : %v", err)
		return nil
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var f string
		if rows.Scan(&f) == nil {
			out = append(out, f)
		}
	}
	return out
}

// removePieces supprime les fichiers APRÈS la suppression des lignes : un fichier orphelin passe, une ligne orpheline non.
func (s *Store) removePieces(files []string) {
	for _, f := range files {
		if s.piecesDir == "" || f == "" || f != filepath.Base(f) {
			continue
		}
		if err := os.Remove(filepath.Join(s.piecesDir, f)); err != nil && !errors.Is(err, os.ErrNotExist) {
			log.Printf("pièce %s : %v", f, err)
		}
	}
}

// sweepPieces range dans pieces/orphelins, au démarrage du serveur, les fichiers vieux de plus d'une heure qu'aucune
// ligne ne désigne : restes d'un plantage ou de deux remplacements simultanés. Rien n'est supprimé : une base restaurée
// plus ancienne que le dossier, ou une autre base du même dossier, ne doit pas coûter ses pièces. À vider à la main.
func (s *Store) sweepPieces() {
	if s.piecesDir == "" {
		return
	}
	rows, err := s.db.Query(`SELECT file FROM attachments`)
	if err != nil {
		log.Printf("pièces : %v", err)
		return
	}
	known := map[string]bool{}
	for rows.Next() {
		var f string
		if err = rows.Scan(&f); err != nil {
			break
		}
		known[f] = true
	}
	rows.Close()
	if err != nil || rows.Err() != nil {
		log.Printf("pièces : balayage abandonné")
		return
	}
	files, err := os.ReadDir(s.piecesDir)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) { // dossier absent : rien à faire
			log.Printf("pièces : %v", err)
		}
		return
	}
	aside, n := filepath.Join(s.piecesDir, "orphelins"), 0
	for _, f := range files {
		info, err := f.Info()
		if err != nil || !info.Mode().IsRegular() || known[f.Name()] || time.Since(info.ModTime()) < time.Hour {
			continue
		}
		if err = os.MkdirAll(aside, 0o700); err == nil {
			err = os.Rename(filepath.Join(s.piecesDir, f.Name()), filepath.Join(aside, f.Name()))
		}
		if err != nil {
			log.Printf("pièces : %v", err)
			continue
		}
		n++
	}
	if n > 0 {
		log.Printf("pièces : %d fichier(s) sans dépense rangé(s) dans %s", n, aside)
	}
}

// writePiece écrit le fichier sous un nom au hasard, par un fichier temporaire du même dossier puis rename.
func (s *Store) writePiece(data []byte) (string, error) {
	if s.piecesDir == "" {
		return "", errors.New("pas de dossier pour les pièces jointes")
	}
	if err := os.MkdirAll(s.piecesDir, 0o700); err != nil {
		return "", err
	}
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	name := hex.EncodeToString(raw[:])
	tmp, err := os.CreateTemp(s.piecesDir, ".envoi-*") // 0600
	if err != nil {
		return "", err
	}
	_, err = tmp.Write(data)
	if err == nil {
		err = tmp.Sync() // sur le disque avant sa ligne en base : une coupure de courant laisserait une pièce vide
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp.Name(), filepath.Join(s.piecesDir, name))
	}
	if err != nil {
		os.Remove(tmp.Name())
		return "", err
	}
	return name, nil
}

// sniffPiece juge le type sur les premiers octets : jamais sur le nom ni sur le Content-Type envoyé.
// Rend un type vide pour tout ce qui n'est pas une photo JPEG, PNG, WebP, HEIC/HEIF ou un PDF (SVG et HTML compris).
func sniffPiece(head []byte) (typ, ext string) {
	if bytes.HasPrefix(head, []byte("%PDF-")) {
		return "application/pdf", ".pdf"
	}
	if len(head) >= 12 && string(head[4:8]) == "ftyp" { // la bibliothèque standard ne connaît pas HEIC
		switch string(head[8:12]) {
		case "heic", "heix", "hevc", "hevx", "heim", "heis", "hevm", "hevs":
			return "image/heic", ".heic"
		case "mif1", "msf1", "heif":
			return "image/heif", ".heif"
		}
		return "", ""
	}
	switch http.DetectContentType(head) {
	case "image/jpeg":
		return "image/jpeg", ".jpg"
	case "image/png":
		return "image/png", ".png"
	case "image/webp":
		return "image/webp", ".webp"
	}
	return "", ""
}

// pieceName nettoie le nom envoyé : plus de chemin, de caractère de contrôle, de guillemet ni de marque de sens d'écriture,
// borné, et l'extension est celle du type détecté (un « facture.bat » qui est un PDF ne se télécharge pas en .bat).
func pieceName(orig, ext string) string {
	if i := strings.LastIndexAny(orig, `/\`); i >= 0 {
		orig = orig[i+1:]
	}
	if i := strings.LastIndex(orig, "."); i > 0 {
		orig = orig[:i]
	}
	orig = strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || unicode.IsMark(r) || strings.ContainsRune(" .-_()+,&@#'’", r) {
			return r
		}
		return '_'
	}, orig)
	if rs := []rune(orig); len(rs) > 80 {
		orig = string(rs[:80])
	}
	orig = strings.Trim(orig, " ._")
	if orig == "" {
		orig = "piece"
	}
	return orig + ext
}

func humanSize(pg page, n int64) string {
	num := func(v float64) string {
		s := strconv.FormatFloat(v, 'f', 1, 64)
		if pg.Lang != "en" {
			s = strings.Replace(s, ".", ",", 1)
		}
		return s
	}
	switch {
	case n < 1000:
		return fmt.Sprintf("%d %s", n, pg.T("o"))
	case n < 1000*1000:
		return num(float64(n)/1000) + " " + pg.T("Ko")
	}
	return num(float64(n)/1e6) + " " + pg.T("Mo")
}

// webPiece sert le fichier. Il n'est jamais interprété par le navigateur comme une page du site : type fixé à l'envoi,
// nosniff, CSP qui interdit tout et isole, et téléchargement forcé pour le PDF (un lecteur PDF peut exécuter du script).
func (s *server) webPiece(w http.ResponseWriter, r *http.Request, c wctx) error {
	b, err := s.loadBill(w, r, c)
	if errors.Is(err, errNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	a, err := s.st.Attachment(c.page.P.ID, b.ID)
	if err != nil {
		return err
	}
	var f *os.File
	if a != nil && s.st.piecesDir != "" && a.File == filepath.Base(a.File) {
		f, err = os.Open(filepath.Join(s.st.piecesDir, a.File))
	}
	if err != nil {
		log.Printf("pièce de la dépense %d de %s : %v", b.ID, c.page.P.ID, err) // ligne sans fichier : dossier non restauré ?
	}
	if a == nil {
		s.errorPage(w, c.page, http.StatusNotFound, "Pièce introuvable", "Cette dépense n’a pas de pièce jointe.")
		return nil
	}
	if f == nil && err == nil {
		log.Printf("pièce de la dépense %d de %s : fichier %q illisible", b.ID, c.page.P.ID, a.File)
	}
	if f == nil || err != nil {
		s.errorPage(w, c.page, http.StatusNotFound, "Pièce introuvable", "Le fichier de cette pièce jointe est introuvable sur le serveur.")
		return nil
	}
	defer f.Close()
	kind := "inline"
	if a.Mime == "application/pdf" {
		kind = "attachment"
	}
	disp := mime.FormatMediaType(kind, map[string]string{"filename": a.Name})
	if disp == "" {
		disp = kind
	}
	h := w.Header()
	h.Set("Content-Type", a.Mime)
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Disposition", disp)
	h.Set("Content-Security-Policy", "default-src 'none'; sandbox")
	h.Set("Cache-Control", "private, no-store")
	http.ServeContent(w, r, "", time.Time{}, f)
	return nil
}

func isMultipart(r *http.Request) bool {
	return strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/form-data")
}

var uploadSlots = make(chan struct{}, 2)

// uploadSlot prend une des places d'envoi et borne la lecture du corps à deux minutes. Rend de quoi la libérer,
// ou false si le client est parti avant d'en avoir une.
func uploadSlot(w http.ResponseWriter, r *http.Request) (func(), bool) {
	rc := http.NewResponseController(w)
	rc.SetReadDeadline(time.Now().Add(2 * time.Minute)) // sans effet (erreur ignorée) si la connexion ne le permet pas
	select {
	case uploadSlots <- struct{}{}:
		return func() { <-uploadSlots; rc.SetReadDeadline(time.Time{}) }, true
	case <-r.Context().Done():
		rc.SetReadDeadline(time.Time{})
		return nil, false
	}
}

// checkPiece juge le fichier sans rien écrire : démonstration, type, place du projet pour `copies` exemplaires
// (la dépense exceptBill, qui va être remplacée, n'est pas comptée). Rend 0 s'il passe, sinon le code HTTP et le message (à traduire).
func (s *server) checkPiece(pid string, exceptBill int64, data []byte, copies int) (int, string, error) {
	if s.demo {
		return http.StatusForbidden, "Les pièces jointes sont désactivées sur ce serveur de démonstration.", nil
	}
	if typ, _ := sniffPiece(data[:min(len(data), 512)]); typ == "" {
		return http.StatusUnsupportedMediaType, "Ce type de fichier n’est pas accepté : envoie une photo (JPEG, PNG, WebP, HEIC) ou un PDF.", nil
	}
	// shortcut: plafond fixe par projet, sans réglage ; à rendre réglable si un projet en a vraiment besoin de plus.
	if used, err := s.st.PiecesSize(pid, exceptBill); err != nil {
		return 0, "", err
	} else if used+int64(len(data))*int64(copies) > pieceQuota {
		return http.StatusRequestEntityTooLarge, "Ce projet a atteint la place permise pour ses pièces jointes (500 Mo) : retire d’abord des pièces.", nil
	}
	return 0, "", nil
}

// filePiece écrit le fichier et prépare sa ligne, sans l'enregistrer ; le type et la place sont déjà vérifiés (checkPiece).
func (s *server) filePiece(pid string, data []byte, filename string) (*Attachment, error) {
	typ, ext := sniffPiece(data[:min(len(data), 512)])
	file, err := s.st.writePiece(data)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(data)
	return &Attachment{ProjectID: pid, Name: pieceName(filename, ext), Mime: typ, Size: int64(len(data)),
		SHA256: hex.EncodeToString(sum[:]), Ts: s.now(), File: file}, nil
}

// savePiece vérifie le type et la place du projet, écrit le fichier et l'attache à la dépense, qui est marquée
// modifiée pour que les applis la relisent. Rend 0 si c'est fait, sinon le code HTTP et le message (à traduire).
func (s *server) savePiece(pid string, billID int64, data []byte, filename string) (int, string, error) {
	if status, msg, err := s.checkPiece(pid, billID, data, 1); status != 0 || err != nil {
		return status, msg, err
	}
	a, err := s.filePiece(pid, data, filename)
	if err != nil {
		return 0, "", err
	}
	a.BillID = billID
	old, err := s.st.SetAttachment(a)
	if err != nil {
		s.st.removePieces([]string{a.File}) // la dépense a disparu entre-temps, ou la base a refusé : pas de fichier sans ligne
		if errors.Is(err, errNotFound) {
			return http.StatusNotFound, "Cette dépense n’existe pas ou plus.", nil
		}
		return 0, "", err
	}
	s.st.removePieces([]string{old})
	s.st.TouchBill(pid, billID, s.now())
	return 0, "", nil
}

// TouchBill marque la dépense modifiée : sa pièce jointe a changé. Un échec est seulement noté : la pièce,
// elle, est déjà enregistrée ou retirée.
func (s *Store) TouchBill(projectID string, billID, now int64) {
	if _, err := s.db.Exec(`UPDATE bills SET last_changed=? WHERE id=? AND project_id=?`, now, billID, projectID); err != nil {
		log.Printf("dépense %d de %s non marquée modifiée : %v", billID, projectID, err)
	}
}

func (s *server) webAttach(w http.ResponseWriter, r *http.Request, c wctx) error {
	b, err := s.loadBill(w, r, c)
	if errors.Is(err, errNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	refuse := func(status int, msg string) error {
		return s.billFormPage(w, r, c, b, status, c.page.T(msg))
	}
	if s.demo { // avant de lire le fichier : un envoi refusé ne doit coûter ni mémoire ni place dans la file
		return refuse(http.StatusForbidden, "Les pièces jointes sont désactivées sur ce serveur de démonstration.")
	}
	if c.page.Guest || c.page.P.DeletionDisabled {
		// Remplacer détruit l'ancienne pièce : interdit comme la suppression définitive d'une dépense.
		if cur, err := s.st.Attachment(c.page.P.ID, b.ID); err != nil {
			return err
		} else if cur != nil {
			return s.keepPiece(w, c)
		}
	}
	// Un envoi tient une fois en mémoire : deux à la fois au plus, pour rester sous la mémoire du conteneur. Le corps
	// doit arriver en deux minutes, sinon un envoi au goutte-à-goutte garderait sa place indéfiniment.
	release, ok := uploadSlot(w, r)
	if !ok {
		return nil
	}
	defer release()
	tooBig := func() error {
		return refuse(http.StatusRequestEntityTooLarge, "Ce fichier dépasse la taille permise (10 Mo).")
	}
	if r.ContentLength > pieceMax+pieceSlack {
		return tooBig()
	}
	mr, err := r.MultipartReader()
	if err != nil {
		return refuse(http.StatusUnprocessableEntity, "Aucun fichier reçu.")
	}
	var part *multipart.Part
	for {
		if part, err = mr.NextPart(); err != nil {
			var big *http.MaxBytesError
			if errors.As(err, &big) {
				return tooBig()
			}
			return refuse(http.StatusUnprocessableEntity, "Aucun fichier reçu.")
		}
		if part.FormName() == "file" {
			break
		}
	}
	var buf bytes.Buffer
	buf.Grow(int(min(max(r.ContentLength, 0), pieceMax)) + bytes.MinRead) // d'un seul bloc : pas de copies en grandissant
	if _, err := buf.ReadFrom(io.LimitReader(part, pieceMax+1)); err != nil {
		var big *http.MaxBytesError
		if errors.As(err, &big) {
			return tooBig()
		}
		return refuse(http.StatusUnprocessableEntity, "Aucun fichier reçu.")
	}
	data, filename := buf.Bytes(), part.FileName()
	if len(data) > pieceMax {
		return tooBig()
	}
	if len(data) == 0 && filename == "" {
		return refuse(http.StatusUnprocessableEntity, "Aucun fichier reçu.")
	}
	if status, msg, err := s.savePiece(c.page.P.ID, b.ID, data, filename); err != nil {
		return err
	} else if status == http.StatusNotFound {
		s.errorPage(w, c.page, status, "Dépense introuvable", msg)
		return nil
	} else if status != 0 {
		return refuse(status, msg)
	}
	s.record(c.page.P, c.actor, "attach", billLine(*b), b.ID, false)
	return done(w, r, c.page.Base+"/d/"+strconv.FormatInt(b.ID, 10), "attached")
}

// keepPiece refuse de retirer ou de remplacer une pièce : le fichier serait perdu, sans corbeille.
func (s *server) keepPiece(w http.ResponseWriter, c wctx) error {
	msg := "Ce projet n’autorise pas la suppression des dépenses."
	if c.page.Guest {
		msg = "Une personne invitée peut joindre un fichier, pas le retirer ni le remplacer."
	}
	s.errorPage(w, c.page, http.StatusForbidden, "Suppression désactivée", msg)
	return nil
}

func (s *server) webDetach(w http.ResponseWriter, r *http.Request, c wctx) error {
	b, err := s.loadBill(w, r, c)
	if errors.Is(err, errNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if c.page.Guest || c.page.P.DeletionDisabled {
		return s.keepPiece(w, c)
	}
	old, err := s.st.DropAttachment(c.page.P.ID, b.ID)
	if err != nil {
		return err
	}
	if old != "" {
		s.st.removePieces([]string{old})
		s.st.TouchBill(c.page.P.ID, b.ID, s.now())
		s.record(c.page.P, c.actor, "detach", billLine(*b), b.ID, false)
	}
	return done(w, r, c.page.Base+"/d/"+strconv.FormatInt(b.ID, 10), "detached")
}

package main

// Export et import complets d'un projet, en JSON versionné. L'export ne contient ni lien d'invité (un jeton
// est un secret), ni mot de passe d'appli, ni partage par compte : l'import crée toujours un NOUVEAU projet
// pour la personne connectée, jamais d'écrasement.

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	exportFormat  = "ardoise-project"
	exportVersion = 1
	importMax     = 5 << 20 // taille du fichier d'import
	importSlack   = 1 << 20 // marge du corps multipart autour du fichier
	importPath    = "POST /projets/importer"

	maxImportMembers = 200
	maxImportLabels  = 200
	maxImportBills   = 20000
	maxImportOwers   = 200000
	maxText          = 200  // noms, libellés, devise
	maxComment       = 5000 // commentaire de dépense
	maxBillWhat      = 5000 // libellé de dépense : MoneyBuster n'a pas de limite, un export doit pouvoir revenir
)

type exportLabel struct {
	ID    int64   `json:"id"`
	Name  *string `json:"name"`
	Color *string `json:"color"`
	Icon  *string `json:"icon"`
	Order int64   `json:"order"`
	OldID *string `json:"old_id,omitempty"` // moyens de paiement seulement
}

type exportMember struct {
	ID        int64   `json:"id"`
	Name      string  `json:"name"`
	Weight    float64 `json:"weight"`
	Activated bool    `json:"activated"`
	Color     *string `json:"color"`
	UserID    *string `json:"user_id"`
}

type exportBill struct {
	ID              int64   `json:"id"`
	What            string  `json:"what"`
	Amount          float64 `json:"amount"`
	Timestamp       int64   `json:"timestamp"`
	PayerID         int64   `json:"payer_id"`
	OwerIDs         []int64 `json:"owers"`
	CategoryID      int64   `json:"category_id"`
	PaymentModeID   int64   `json:"payment_mode_id"`
	PaymentMode     string  `json:"payment_mode"`
	Comment         string  `json:"comment"`
	Repeat          string  `json:"repeat"`
	RepeatFreq      int64   `json:"repeat_frequency"`
	RepeatAllActive bool    `json:"repeat_all_active"`
	RepeatUntil     *string `json:"repeat_until"`
	RepeatSkip      string  `json:"repeat_skip,omitempty"`
	RepeatResume    string  `json:"repeat_resume,omitempty"` // le jour où le projet est sorti des archives ; absent des fichiers plus anciens
	RepeatDay       int64   `json:"repeat_day,omitempty"`    // le jour du mois visé quand la date a reculé (31 devenu 30) ; absent des fichiers plus anciens
	TicketTotal     float64 `json:"ticket_total,omitempty"`  // le total du ticket découpé dont elle vient ; absent des fichiers plus anciens
	Deleted         bool    `json:"deleted"`                 // dans la corbeille
}

type exportBudget struct {
	CategoryID int64   `json:"category_id"`
	Amount     float64 `json:"amount"`
}

type projectFile struct {
	Format   string `json:"format"`
	Version  int    `json:"version"`
	Exported int64  `json:"exported_at"`
	Project  struct {
		Name             string  `json:"name"`
		Currency         *string `json:"currency"`
		CategorySort     string  `json:"category_sort"`
		PaymentModeSort  string  `json:"payment_mode_sort"`
		DeletionDisabled bool    `json:"deletion_disabled"`
		Archived         bool    `json:"archived,omitempty"` // absent des fichiers plus anciens
	} `json:"project"`
	Members      []exportMember `json:"members"`
	Categories   []exportLabel  `json:"categories"`
	PaymentModes []exportLabel  `json:"payment_modes"`
	Bills        []exportBill   `json:"bills"`
	Budgets      []exportBudget `json:"budgets,omitempty"` // plafonds mensuels par catégorie ; absent des fichiers plus anciens
}

func (s *server) webExportJSON(w http.ResponseWriter, r *http.Request, c wctx) error {
	pid, p := c.page.P.ID, c.page.P
	f := projectFile{Format: exportFormat, Version: exportVersion, Exported: s.now(),
		Members: []exportMember{}, Categories: []exportLabel{}, PaymentModes: []exportLabel{}, Bills: []exportBill{}}
	f.Project.Name, f.Project.Currency, f.Project.CategorySort, f.Project.PaymentModeSort, f.Project.DeletionDisabled =
		p.Name, p.CurrencyName, p.CategorySort, p.PaymentModeSort, p.DeletionDisabled
	f.Project.Archived = p.ArchivedTs != nil
	for _, m := range c.members {
		f.Members = append(f.Members, exportMember{m.ID, m.Name, m.Weight, m.Activated, m.Color, m.UserID})
	}
	for table, dst := range map[string]*[]exportLabel{"categories": &f.Categories, "payment_modes": &f.PaymentModes} {
		labels, err := s.st.Labels(pid, table, "a")
		if err != nil {
			return err
		}
		for _, l := range labels {
			*dst = append(*dst, exportLabel{l.ID, l.Name, l.Color, l.Icon, l.Order, l.OldID})
		}
	}
	bills, err := s.st.Bills(pid, BillFilter{})
	if err != nil {
		return err
	}
	for _, b := range bills {
		f.Bills = append(f.Bills, exportBill{b.ID, b.What, b.Amount, b.Timestamp, b.PayerID, b.OwerIDs, b.CategoryID,
			b.PaymentModeID, b.PaymentMode, b.Comment, b.Repeat, b.RepeatFreq, b.RepeatAllActive != 0, b.RepeatUntil, b.RepeatSkip, b.RepeatResume, b.RepeatDay, b.TicketTotal, b.Deleted != 0})
	}
	caps, err := s.st.Budgets(pid)
	if err != nil {
		return err
	}
	for _, l := range f.Categories {
		if a, ok := caps[l.ID]; ok {
			f.Budgets = append(f.Budgets, exportBudget{l.ID, a})
		}
	}
	body, err := json.Marshal(f) // sans mise en page : indenté, un gros projet dépassait importMax
	if err != nil {
		return err
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="ardoise-`+slug(pid)+`.json"`)
	_, err = w.Write(append(body, '\n'))
	return err
}

// importErr : un refus lisible. format est une phrase française traduite à l'affichage ; arg nomme le champ fautif.
type importErr struct{ format, arg string }

func (e *importErr) Error() string { return e.format + " " + e.arg }

func bad(format string, a ...any) *importErr {
	e := &importErr{format: format}
	if len(a) > 0 {
		e.arg = fmt.Sprint(a...)
	}
	return e
}

// Bornes communes à la saisie, à l'API et aux imports : ce qui entre doit pouvoir revenir d'un export.
func okTimestamp(ts int64) bool { return ts >= 0 && ts <= 4102444800 } // 1970 à 2099

func okWeight(w float64) bool { return w > 0 && w <= 1e6 }

func okName(s string) bool { return strings.TrimSpace(s) != "" && okText(s, 100) }

func okText(s string, max int) bool { return utf8.ValidString(s) && utf8.RuneCountInString(s) <= max }

func okOptText(s *string, max int) bool { return s == nil || okText(*s, max) }

// decodeProject lit et valide un export : format, version, tailles, références, montants.
func decodeProject(r io.Reader) (*projectFile, *importErr) {
	var f projectFile
	dec := json.NewDecoder(r)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&f); err != nil {
		return nil, bad("Fichier illisible : ce n’est pas un export de projet Ardoise valide.")
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, bad("Fichier illisible : ce n’est pas un export de projet Ardoise valide.")
	}
	if f.Format != exportFormat || f.Version != exportVersion {
		return nil, bad("Ce fichier n’est pas un export Ardoise de version 1.")
	}
	if e := validateProject(&f); e != nil {
		return nil, e
	}
	return &f, nil
}

// validateProject valide la structure d'un projet à importer, qu'elle vienne du JSON ou d'une conversion de CSV :
// tailles, références, montants. C'est la seule porte avant ImportProject.
func validateProject(f *projectFile) *importErr {
	const inv = "Export invalide, à corriger près de : %s"
	name := strings.TrimSpace(f.Project.Name)
	if !okName(name) || !okOptText(f.Project.Currency, 32) {
		return bad(inv, "project")
	}
	f.Project.Name = name
	for _, v := range []*string{&f.Project.CategorySort, &f.Project.PaymentModeSort} {
		if *v == "" {
			*v = "a"
		}
		if len(*v) != 1 || !strings.Contains("amur", *v) {
			return bad(inv, "project sort")
		}
	}
	if len(f.Members) > maxImportMembers || len(f.Categories) > maxImportLabels || len(f.PaymentModes) > maxImportLabels || len(f.Bills) > maxImportBills {
		return bad("Export trop volumineux (limites : 200 personnes, 200 catégories, 200 moyens de paiement, 20 000 dépenses).")
	}
	members := map[int64]bool{}
	for i, m := range f.Members {
		where := fmt.Sprintf("members[%d]", i)
		if m.ID <= 0 || members[m.ID] || !okName(m.Name) ||
			math.IsNaN(m.Weight) || math.IsInf(m.Weight, 0) || m.Weight < 0 || m.Weight > 1e6 ||
			!okOptText(m.Color, 32) || !okOptText(m.UserID, maxText) {
			return bad(inv, where)
		}
		members[m.ID] = true
	}
	labelIDs := map[string]map[int64]bool{"categories": {0: true, categoryReimburse: true}, "payment_modes": {0: true}}
	for table, list := range map[string][]exportLabel{"categories": f.Categories, "payment_modes": f.PaymentModes} {
		for i, l := range list {
			if l.ID <= 0 || labelIDs[table][l.ID] || !okOptText(l.Name, 100) || !okOptText(l.Color, 32) ||
				!okOptText(l.Icon, 64) || !okOptText(l.OldID, 32) {
				return bad(inv, fmt.Sprintf("%s[%d]", table, i))
			}
			labelIDs[table][l.ID] = true
		}
	}
	capped := map[int64]bool{}
	for i, b := range f.Budgets {
		if !labelIDs["categories"][b.CategoryID] || b.CategoryID <= 0 || b.CategoryID == categoryReimburse || capped[b.CategoryID] ||
			math.IsNaN(b.Amount) || math.IsInf(b.Amount, 0) || b.Amount < 0 || b.Amount >= 1e9 {
			return bad(inv, fmt.Sprintf("budgets[%d]", i))
		}
		capped[b.CategoryID] = true
	}
	owers := 0
	for i, b := range f.Bills {
		where := fmt.Sprintf("bills[%d]", i)
		okRepeat := b.Repeat == "" || (len(b.Repeat) == 1 && strings.Contains(frequencies, b.Repeat))
		okPM := len(b.PaymentMode) <= 8 && utf8.ValidString(b.PaymentMode)
		okUntil := true
		if b.RepeatUntil != nil && *b.RepeatUntil != "" {
			_, perr := time.Parse("2006-01-02", *b.RepeatUntil)
			okUntil = perr == nil
		}
		if !okText(b.What, maxBillWhat) || !okText(b.Comment, maxComment) || math.IsNaN(b.Amount) || math.IsInf(b.Amount, 0) ||
			math.Abs(b.Amount) >= 1e9 || !okTimestamp(b.Timestamp) || !okRepeat || !okPM || !okUntil || !validSkip(b.RepeatSkip) || !validSkip(b.RepeatResume) ||
			!(b.TicketTotal >= 0 && b.TicketTotal < 1e9) || // écrit ainsi, NaN est refusé aussi
			b.RepeatFreq < 0 || b.RepeatFreq > 1000 || b.RepeatDay < 0 || b.RepeatDay > 31 || len(b.OwerIDs) > maxImportMembers {
			return bad(inv, where)
		}
		if !members[b.PayerID] {
			return bad(inv, where+".payer_id")
		}
		seen := map[int64]bool{}
		for _, o := range b.OwerIDs {
			if !members[o] || seen[o] {
				return bad(inv, where+".owers")
			}
			seen[o] = true
		}
		// Borne le travail de l'import, qui tient le verrou d'écriture de la base.
		if owers += len(b.OwerIDs); owers > maxImportOwers {
			return bad(inv, where+".owers")
		}
		// L'API de MoneyBuster enregistre une catégorie ou un moyen de paiement sans vérifier qu'il existe :
		// un export doit rester réimportable, on les ramène à « aucun ».
		if !labelIDs["categories"][b.CategoryID] {
			f.Bills[i].CategoryID = 0
		}
		if !labelIDs["payment_modes"][b.PaymentModeID] {
			f.Bills[i].PaymentModeID = 0
		}
	}
	return nil
}

// ImportProject crée un nouveau projet de uid à partir d'un export validé, en une seule transaction.
// L'identifiant est celui du nom du projet, suffixé s'il est pris. Un compte lié à une personne n'est gardé
// que s'il est celui de uid : l'export d'un autre n'a pas à rattacher quelqu'un d'autre au projet.
func (s *Store) ImportProject(f *projectFile, uid string, now int64) (string, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	pid := slug(f.Project.Name)
	for i := 2; ; i++ {
		var n int
		if err := tx.QueryRow(`SELECT COUNT(*) FROM projects WHERE id=?`, pid).Scan(&n); err != nil {
			return "", err
		}
		if n == 0 {
			break
		}
		pid = slug(f.Project.Name) + "-" + fmt.Sprint(i)
	}
	// Un projet archivé le reste : actif, ses dépenses répétées manquées se créeraient toutes à l'heure suivante.
	var archived *int64
	if f.Project.Archived {
		archived = &now
	}
	if _, err := tx.Exec(`INSERT INTO projects(`+projectCols+`) VALUES(?,?,?,?,?,?,?,?,'n',?)`,
		pid, f.Project.Name, uid, f.Project.Currency, archived, f.Project.DeletionDisabled, f.Project.CategorySort, f.Project.PaymentModeSort, now); err != nil {
		return "", err
	}
	if _, err := tx.Exec(`INSERT OR IGNORE INTO users(id) VALUES(?)`, uid); err != nil {
		return "", err
	}
	members := map[int64]int64{}
	for _, m := range f.Members {
		var user *string
		if m.UserID != nil && *m.UserID == uid {
			user = m.UserID
		}
		res, err := tx.Exec(`INSERT INTO members(project_id, name, weight, activated, color, user_id, last_changed) VALUES(?,?,?,?,?,?,?)`,
			pid, strings.TrimSpace(m.Name), m.Weight, m.Activated, m.Color, user, now)
		if err != nil {
			return "", err
		}
		if members[m.ID], err = res.LastInsertId(); err != nil {
			return "", err
		}
	}
	labels := map[string]map[int64]int64{"categories": {0: 0, categoryReimburse: categoryReimburse}, "payment_modes": {0: 0}}
	for table, list := range map[string][]exportLabel{"categories": f.Categories, "payment_modes": f.PaymentModes} {
		for _, l := range list {
			var res sql.Result
			if table == "payment_modes" {
				res, err = tx.Exec(`INSERT INTO payment_modes(project_id, old_id, name, color, icon, ord) VALUES(?,?,?,?,?,?)`,
					pid, l.OldID, l.Name, l.Color, l.Icon, l.Order)
			} else {
				res, err = tx.Exec(`INSERT INTO categories(project_id, name, color, icon, ord) VALUES(?,?,?,?,?)`,
					pid, l.Name, l.Color, l.Icon, l.Order)
			}
			if err != nil {
				return "", err
			}
			if labels[table][l.ID], err = res.LastInsertId(); err != nil {
				return "", err
			}
		}
	}
	for _, b := range f.Budgets {
		if _, err := tx.Exec(`INSERT INTO budgets(project_id, category_id, amount) VALUES(?,?,?)`,
			pid, labels["categories"][b.CategoryID], b.Amount); err != nil {
			return "", err
		}
	}
	for _, e := range f.Bills {
		b := Bill{ProjectID: pid, What: e.What, Comment: e.Comment, Amount: e.Amount, Timestamp: e.Timestamp, PayerID: members[e.PayerID],
			CategoryID: labels["categories"][e.CategoryID], PaymentModeID: labels["payment_modes"][e.PaymentModeID],
			PaymentMode: e.PaymentMode, Repeat: e.Repeat, RepeatFreq: max(e.RepeatFreq, 1), RepeatUntil: e.RepeatUntil, RepeatSkip: e.RepeatSkip, RepeatResume: e.RepeatResume, RepeatDay: e.RepeatDay, TicketTotal: e.TicketTotal, LastChanged: now}
		if b.PaymentMode == "" {
			b.PaymentMode = "n"
		}
		if b.Repeat == "" {
			b.Repeat = "n"
		}
		if b.RepeatUntil != nil && *b.RepeatUntil == "" {
			b.RepeatUntil = nil
		}
		// Le jour visé n'a de sens que pour un rythme au mois ou à l'an, au-delà du jour de la date (comme recur.go l'écrit).
		if (b.Repeat != "m" && b.Repeat != "y") || e.RepeatDay <= int64(time.Unix(b.Timestamp, 0).Day()) {
			b.RepeatDay = 0
		}
		if e.RepeatAllActive {
			b.RepeatAllActive = 1
		}
		if e.Deleted {
			b.Deleted = 1
		}
		owers := []int64{}
		for _, o := range e.OwerIDs {
			owers = append(owers, members[o])
		}
		if err := saveBill(tx, &b, owers); err != nil {
			return "", err
		}
	}
	return pid, tx.Commit()
}

func (s *server) webImportProject(w http.ResponseWriter, r *http.Request, c wctx) error {
	refuse := func(status int, e *importErr) error {
		msg := c.page.T(e.format)
		if strings.Contains(e.format, "%s") {
			msg = c.page.Tf(e.format, e.arg)
		}
		return s.projectsPage(w, c, status, msg)
	}
	if s.demo {
		return refuse(http.StatusForbidden, bad("L’import de fichier est désactivé sur ce serveur de démonstration."))
	}
	if err := r.ParseMultipartForm(importMax + importSlack); err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			return refuse(http.StatusRequestEntityTooLarge, bad("Le fichier dépasse la taille permise (5 Mo)."))
		}
		return refuse(http.StatusUnprocessableEntity, bad("Aucun fichier reçu."))
	}
	defer r.MultipartForm.RemoveAll()
	file, hdr, err := r.FormFile("file")
	if err != nil {
		return refuse(http.StatusUnprocessableEntity, bad("Aucun fichier reçu."))
	}
	defer file.Close()
	// Le corps entier est borné par web() ; le fichier seul l'est ici, 5 Mo exacts.
	data, err := io.ReadAll(io.LimitReader(file, importMax+1))
	if err != nil {
		return err
	}
	if len(data) > importMax {
		return refuse(http.StatusRequestEntityTooLarge, bad("Le fichier dépasse la taille permise (5 Mo)."))
	}
	f, ierr := decodeUpload(data, hdr.Filename)
	if ierr != nil {
		return refuse(http.StatusUnprocessableEntity, ierr)
	}
	pid, err := s.st.ImportProject(f, c.uid, s.now())
	if err != nil {
		return err
	}
	return done(w, r, "/p/"+url.PathEscape(pid)+"/reglages", "imported")
}

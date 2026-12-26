package main

// Dépenses venues d'Actual Budget ou d'un voyage de TREK : la personne dépose l'export CSV et coche les opérations
// à ajouter au projet. Rien n'est gardé entre les deux envois : le formulaire de tri porte les opérations.
// Colonnes de TREK : buildCostsCsv, client/src/components/Budget/costsModel.ts (en-tête toujours en anglais).
// Colonnes d'Actual : loot-core/src/server/transactions/export/export-to-csv.ts (Account, Date, Payee, Notes,
// Category, Amount… ; une opération découpée a une ligne mère à 0 puis une ligne par part).

import (
	"bytes"
	"errors"
	"io"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	actualMax     = 300 // opérations par envoi
	actualWhatMax = 300 // comme la saisie d'une dépense
)

// actualNoise : le préfixe d'une opération découpée et les mots-clés, que la note porte en plus de son texte.
var actualNoise = regexp.MustCompile(`^\(SPLIT (INTO \w+|\d+ OF \d+)\) ?|(^|\s)#[^\s#]+`)

type actualRow struct {
	N               int
	Ext             string // identifiant d'une opération déposée par l'API
	What, Date, Day string // Date : AAAA-MM-JJ ; Day : le jour affiché
	Amount          float64
	CategoryID      int64
	Category, Icon  string
	Already         string // le libellé de la dépense qui ressemble
	Pick            bool
	Undated         bool  // sans date dans TREK : décochée, un second envoi du fichier ne la reconnaîtrait pas
	PayerID         int64 // à choisir par ligne pour TREK, dont le fichier ne dit pas qui a payé
}

type actualPage struct {
	page
	Error, Idem string
	Rows        []actualRow
	Income      int
	Trek        bool
	Inbox       bool // déposées par l'API (inbox.go), pas lues dans un fichier
	PayerID     int64
	Payers      []Member
}

// actualText retire l'apostrophe qu'Actual met devant un texte qu'un tableur prendrait pour une formule.
func actualText(s string) string {
	if len(s) > 1 && s[0] == '\'' && strings.ContainsRune("=+-@", rune(s[1])) {
		s = s[1:]
	}
	return strings.TrimSpace(s)
}

// readActual rend les sorties d'argent du fichier et le nombre de rentrées laissées de côté.
func readActual(data []byte) ([]actualRow, int, *importErr) {
	if len(bytes.TrimSpace(data)) == 0 {
		return nil, 0, bad("Aucune opération sortante dans ce fichier.")
	}
	head, rows, lines, ierr := readCSV(data, ',')
	if ierr != nil {
		return nil, 0, ierr
	}
	cDate, cPayee, cNotes, cCat, cAmount := indexOf(head, "date"), indexOf(head, "payee"), indexOf(head, "notes"), indexOf(head, "category"), indexOf(head, "amount")
	cSplit := indexOf(head, "split_amount")
	if cDate < 0 || cPayee < 0 || cAmount < 0 {
		return nil, 0, bad("Ce fichier ne vient pas d’Actual Budget : il manque la date, le bénéficiaire ou le montant.")
	}
	var out []actualRow
	income := 0
	for i, rec := range rows[1:] {
		line := ligne(lines[i+1])
		amount := cell(rec, cAmount)
		// Le filtre d'Actual a gardé la mère sans ses parts : leur nombre est alors « undefined », et la mère porte le total.
		if cSplit >= 0 && strings.HasPrefix(cell(rec, cNotes), "(SPLIT INTO undefined)") {
			amount = cell(rec, cSplit)
		}
		cents, ok := parseCents(amount)
		if !ok {
			return nil, 0, bad("Montant illisible, à corriger près de : %s", line)
		}
		if cents == 0 { // la ligne mère d'une opération découpée : ses parts suivent
			continue
		}
		if cents > 0 {
			income++
			continue
		}
		date := cell(rec, cDate)
		if _, ok := parseDay(date); !ok {
			return nil, 0, bad("Date illisible, à corriger près de : %s", line)
		}
		if len(out) == actualMax {
			return nil, 0, bad("Trop d’opérations d’un coup (300 au plus) : resserre le filtre dans Actual.")
		}
		what := actualText(cell(rec, cPayee))
		if what == "" {
			what = strings.TrimSpace(actualNoise.ReplaceAllString(actualText(cell(rec, cNotes)), ""))
		}
		if !utf8.ValidString(what) {
			return nil, 0, bad("Libellé ou nom invalide ou trop long, à corriger près de : %s", line)
		}
		if r := []rune(what); len(r) > actualWhatMax {
			what = string(r[:actualWhatMax])
		}
		out = append(out, actualRow{N: len(out), What: what, Date: date, Amount: float64(-cents) / 100, Category: actualText(cell(rec, cCat))})
	}
	return out, income, nil
}

// trekDays : les écritures de date de l'export, qui suivent la langue de TREK, espaces et point final retirés.
var trekDays = []string{"2006-01-02", "02/01/2006", "02.01.2006", "02-01-2006", "01/02/2006", "2006/01/02", "2006.01.02"}

func trekDay(rec []string) string {
	return strings.TrimSuffix(strings.ReplaceAll(cell(rec, 0), " ", ""), ".")
}

// trekLayout rend l'écriture qui lit toutes les dates. Quand jour/mois et mois/jour passent tous les deux, un voyage se
// tient : l'écriture qui l'étale le moins est la bonne.
// shortcut: une seule date au jour 12 ou avant est lue jour/mois, à revoir si quelqu'un exporte en anglais américain.
func trekLayout(rows [][]string) string {
	best, span := "", time.Duration(0)
next:
	for _, l := range trekDays {
		var first, last time.Time
		for _, rec := range rows {
			d := trekDay(rec)
			if d == "" {
				continue
			}
			t, err := time.Parse(l, d)
			if err != nil || t.Year() > 2200 { // le calendrier thaï est en avance de 543 ans
				continue next
			}
			if first.IsZero() || t.Before(first) {
				first = t
			}
			if t.After(last) {
				last = t
			}
		}
		if best == "" || last.Sub(first) < span {
			best, span = l, last.Sub(first)
		}
	}
	return best
}

// readTrek rend les dépenses d'un voyage de TREK, en euros, et le nombre de remboursements laissés de côté.
func readTrek(data []byte, today string) ([]actualRow, int, *importErr) {
	head, rows, lines, ierr := readCSV(data, ';')
	if ierr != nil {
		return nil, 0, ierr
	}
	// Montant dans la monnaie affichée : la dernière colonne « Amount (…) ». Ardoise compte en euros.
	cName, cCat, cAmount := indexOf(head, "name"), indexOf(head, "category"), len(head)-2
	if cName < 0 || cAmount < 0 || !strings.HasPrefix(head[cAmount], "amount (") {
		return nil, 0, bad("Ce fichier ne vient ni d’Actual Budget ni de TREK.")
	}
	if head[cAmount] != "amount (eur)" {
		return nil, 0, bad("Ce voyage n’est pas affiché en euros : choisis l’euro dans l’onglet Coûts de TREK, puis exporte de nouveau.")
	}
	layout := trekLayout(rows[1:])
	if layout == "" {
		return nil, 0, bad("Les dates de ce fichier ne sont pas lisibles.")
	}
	var out []actualRow
	refunds := 0
	for i, rec := range rows[1:] {
		line := ligne(lines[i+1])
		cents, ok := parseCents(cell(rec, cAmount))
		if !ok {
			return nil, 0, bad("Montant illisible, à corriger près de : %s", line)
		}
		if cents < 0 {
			refunds++
		}
		if cents <= 0 {
			continue
		}
		if len(out) == actualMax {
			return nil, 0, bad("Trop d’opérations d’un coup (300 au plus) : découpe le fichier.")
		}
		date := today // une dépense sans date dans TREK
		if d := trekDay(rec); d != "" {
			t, _ := time.Parse(layout, d) // déjà lue par trekLayout
			date = t.Format("2006-01-02")
			if _, ok := parseDay(date); !ok {
				return nil, 0, bad("Date illisible, à corriger près de : %s", line)
			}
		}
		what := actualText(cell(rec, cName))
		if !utf8.ValidString(what) {
			return nil, 0, bad("Libellé ou nom invalide ou trop long, à corriger près de : %s", line)
		}
		if r := []rune(what); len(r) > actualWhatMax {
			what = string(r[:actualWhatMax])
		}
		out = append(out, actualRow{N: len(out), What: what, Date: date, Amount: float64(cents) / 100, Category: actualText(cell(rec, cCat)), Undated: trekDay(rec) == ""})
	}
	return out, refunds, nil
}

// fillActual ajoute ce que le projet sait : jour affiché, catégorie du même nom, dépense qui ressemble.
func (s *server) fillActual(c wctx, d *actualPage) error {
	cats, err := s.st.Labels(c.page.P.ID, "categories", "a")
	if err != nil {
		return err
	}
	now := time.Unix(s.now(), 0)
	for i := range d.Rows {
		row := &d.Rows[i]
		// L'export d'un compte entier écrit « Groupe: Catégorie », celui d'un filtre la catégorie seule.
		name := row.Category
		short := name
		if j := strings.LastIndex(name, ": "); j >= 0 {
			short = name[j+2:]
		}
		row.Category = ""
		for _, l := range cats {
			if l.Name != nil && (l.ID == row.CategoryID || row.CategoryID == 0 && name != "" && (norm(*l.Name) == norm(name) || norm(*l.Name) == norm(short))) {
				row.CategoryID, row.Category = l.ID, *l.Name
				if l.Icon != nil {
					row.Icon = *l.Icon
				}
				break
			}
		}
		if row.Category == "" {
			row.CategoryID = 0
		}
		day, err := time.ParseInLocation("2006-01-02", row.Date, time.Local)
		if err != nil {
			return err
		}
		row.Day = dayLabel(c.page, day.Add(12*time.Hour), now)
	}
	// Une dépense saisie ne couvre qu'une opération : deux cafés au même prix sont deux dépenses. Le même jour passe
	// d'abord pour toutes les lignes, puis la banque : elle date souvent l'opération après l'achat, jusqu'à quatre jours.
	used := map[int64]bool{}
	for _, days := range [][2]int{{0, 1}, {-4, 2}} {
		for i := range d.Rows {
			row := &d.Rows[i]
			if row.Already != "" {
				continue
			}
			day, _ := time.ParseInLocation("2006-01-02", row.Date, time.Local) // déjà lue plus haut
			found, err := s.st.SimilarBills(c.page.P.ID, row.Amount, day.AddDate(0, 0, days[0]).Unix(), day.AddDate(0, 0, days[1]).Unix())
			if err != nil {
				return err
			}
			for _, b := range found {
				if !used[b.ID] {
					used[b.ID], row.Already = true, b.What
					break
				}
			}
		}
	}
	return nil
}

func (s *server) actualPage(c wctx) *actualPage {
	d := &actualPage{page: c.page, Idem: newIdem()}
	d.Title, d.Tab, d.Sub = c.page.T("Ajouter depuis Actual Budget ou TREK"), "reglages", true
	for _, m := range c.members {
		if m.Activated {
			d.Payers = append(d.Payers, m)
		}
	}
	if c.page.Me != nil && c.page.Me.Activated {
		d.PayerID = c.page.Me.ID
	}
	return d
}

func (s *server) webActual(w http.ResponseWriter, r *http.Request, c wctx) error {
	d := s.actualPage(c)
	if r.URL.Query().Get("fichier") != "" {
		return s.render(w, http.StatusOK, "actual.html", d)
	}
	var err error
	if d.Rows, err = s.st.Inbox(c.page.P.ID, c.uid); err != nil {
		return err
	}
	d.Inbox = len(d.Rows) > 0
	if err := s.fillActual(c, d); err != nil {
		return err
	}
	s.proposeRows(c, d)
	return s.render(w, http.StatusOK, "actual.html", d)
}

func (s *server) webActualFile(w http.ResponseWriter, r *http.Request, c wctx) error {
	d := s.actualPage(c)
	refuse := func(status int, e *importErr) error {
		d.Error = c.page.T(e.format)
		if strings.Contains(e.format, "%s") {
			d.Error = c.page.Tf(e.format, e.arg)
		}
		return s.render(w, status, "actual.html", d)
	}
	if s.demo {
		return refuse(http.StatusForbidden, bad("L’import de fichier est désactivé sur ce serveur de démonstration."))
	}
	file, _, err := r.FormFile("file") // le corps est borné à 1 Mo par web()
	if err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			return refuse(http.StatusRequestEntityTooLarge, bad("Le fichier dépasse la taille permise (1 Mo)."))
		}
		return refuse(http.StatusUnprocessableEntity, bad("Aucun fichier reçu."))
	}
	defer file.Close()
	data, err := io.ReadAll(file)
	if err != nil {
		return err
	}
	data = bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))
	var rows []actualRow
	var income int
	var ierr *importErr
	if d.Trek = bytes.HasPrefix(data, []byte("Date;Name;")); d.Trek {
		rows, income, ierr = readTrek(data, time.Unix(s.now(), 0).Format("2006-01-02"))
	} else {
		rows, income, ierr = readActual(data)
	}
	if ierr != nil {
		return refuse(http.StatusUnprocessableEntity, ierr)
	}
	if len(rows) == 0 {
		return refuse(http.StatusUnprocessableEntity, bad("Aucune opération sortante dans ce fichier."))
	}
	d.Rows, d.Income = rows, income
	if err := s.fillActual(c, d); err != nil {
		return err
	}
	s.proposeRows(c, d)
	return s.render(w, http.StatusOK, "actual.html", d)
}

// proposeRows coche ce qui semble nouveau, au nom de la personne connectée.
func (s *server) proposeRows(c wctx, d *actualPage) {
	for i := range d.Rows {
		if d.Rows[i].What == "" {
			d.Rows[i].What = c.page.T("Opération")
		}
		d.Rows[i].Pick, d.Rows[i].PayerID = d.Rows[i].Already == "" && !d.Rows[i].Undated, d.PayerID
	}
}

func (s *server) webActualAdd(w http.ResponseWriter, r *http.Request, c wctx) error {
	broken := func() error {
		s.errorPage(w, c.page, http.StatusBadRequest, "Formulaire illisible", "Le formulaire envoyé est trop gros ou abîmé.")
		return nil
	}
	if err := r.ParseForm(); err != nil {
		return broken()
	}
	f, d, pid, now := r.PostForm, s.actualPage(c), c.page.P.ID, s.now()
	picked := map[string]bool{}
	for _, v := range f["pick"] {
		picked[v] = true
	}
	n := len(f["what"])
	if n == 0 || n > actualMax || len(f["date"]) != n || len(f["amount"]) != n || len(f["cat"]) != n || len(f["who"]) != 0 && len(f["who"]) != n || len(f["ext"]) != 0 && len(f["ext"]) != n || !validIdem(f.Get("idem")) {
		return broken()
	}
	d.Idem = f.Get("idem")
	d.PayerID, _ = strconv.ParseInt(f.Get("payer"), 10, 64)
	d.Income, _ = strconv.Atoi(f.Get("income"))
	d.Trek, d.Inbox = len(f["who"]) > 0, len(f["ext"]) > 0
	for i := range n {
		cents, ok := parseCents(f["amount"][i])
		_, okDay := parseDay(f["date"][i])
		cat, err := strconv.ParseInt(f["cat"][i], 10, 64)
		if !ok || cents <= 0 || !okDay || err != nil || cat < 0 || !utf8.ValidString(f["what"][i]) {
			return broken()
		}
		payer := d.PayerID
		if d.Trek {
			payer, _ = strconv.ParseInt(f["who"][i], 10, 64)
		}
		ext := ""
		if d.Inbox {
			ext = f["ext"][i]
		}
		d.Rows = append(d.Rows, actualRow{N: i, Ext: ext, PayerID: payer, What: strings.TrimSpace(f["what"][i]), Date: f["date"][i], Amount: float64(cents) / 100, CategoryID: cat, Pick: picked[strconv.Itoa(i)]})
	}
	if err := s.fillActual(c, d); err != nil {
		return err
	}
	fail := func(msg string) error {
		d.Error = msg
		return s.render(w, http.StatusUnprocessableEntity, "actual.html", d)
	}
	var owers []int64
	active := map[int64]bool{}
	for _, m := range d.Payers {
		owers = append(owers, m.ID)
		active[m.ID] = true
	}
	okPayer := true
	for i := range d.Rows {
		if row := &d.Rows[i]; !active[row.PayerID] {
			row.PayerID, d.PayerID = 0, 0 // sinon le navigateur présélectionnerait la première personne
			okPayer = okPayer && !row.Pick
		}
	}
	if !okPayer {
		return fail(c.page.T("Choisis qui a payé."))
	}
	var bills []*Bill
	var billOwers [][]int64
	var keys []string
	for _, row := range d.Rows {
		if !row.Pick {
			continue
		}
		if row.What == "" || utf8.RuneCountInString(row.What) > actualWhatMax {
			return fail(c.page.T("Écris un libellé (300 caractères au plus) pour chaque opération cochée."))
		}
		ts, _ := parseDay(row.Date)
		bills = append(bills, &Bill{ProjectID: pid, What: row.What, Amount: math.Round(row.Amount*100) / 100, Timestamp: ts, PayerID: row.PayerID,
			CategoryID: row.CategoryID, PaymentMode: "n", Repeat: "n", RepeatFreq: 1, LastChanged: now})
		billOwers = append(billOwers, owers)
		// Une clé par opération, sans le libellé ni les cases : un retour arrière corrigé puis renvoyé n'ajoute que le reste.
		keys = append(keys, idemKey(pid, c.uid, url.Values{"idem": {d.Idem}, "n": {strconv.Itoa(row.N)}, "date": {row.Date}, "amount": {strconv.FormatFloat(row.Amount, 'f', 2, 64)}}))
	}
	if d.Inbox { // sans les clés ci-dessous : l'état de chaque opération, lu dans la même transaction, suffit
		picked := len(bills)
		bills, err := s.st.SortInbox(pid, c.uid, d.Rows, bills, owers)
		if err != nil {
			return err
		}
		if len(bills) == 0 {
			return done(w, r, c.page.Base, map[bool]string{true: "sorted", false: "sorted-before"}[picked == 0])
		}
		return s.actualAdded(w, r, c, bills)
	}
	if len(bills) == 0 {
		return fail(c.page.T("Coche au moins une opération."))
	}
	var claimed []string
	release := func(err error) error {
		for _, k := range claimed {
			s.st.IdemRelease(k)
		}
		return err
	}
	var fresh []*Bill
	for i, k := range keys {
		ok, err := s.st.IdemClaim(k, pid, now)
		if err != nil {
			return release(err)
		}
		if ok {
			claimed, fresh = append(claimed, k), append(fresh, bills[i])
		}
	}
	bills = fresh
	if len(bills) == 0 { // double envoi du même formulaire : les dépenses y sont déjà
		return done(w, r, c.page.Base, "added-many")
	}
	if err := s.st.SaveBills(bills, billOwers[:len(bills)]); err != nil { // mêmes personnes pour toutes
		return release(err)
	}
	return s.actualAdded(w, r, c, bills)
}

// actualAdded note les dépenses ajoutées au journal, prévient et revient à la liste.
func (s *server) actualAdded(w http.ResponseWriter, r *http.Request, c wctx, bills []*Bill) error {
	for _, b := range bills {
		s.record(c.page.P, c.actor, "add", billLine(*b), b.ID, false)
		s.checkBudget(c.page.P, *b)
	}
	// Une seule notification pour tout l'envoi.
	if len(bills) == 1 {
		s.notify(c.page.P, c.actor, "add")
	} else {
		s.push(c.page.P, page{Lang: s.ntfyLang}.Tf("%s a ajouté %d dépenses dans %s", c.actor, len(bills), c.page.P.Name))
	}
	return done(w, r, c.page.Base, "added-many")
}

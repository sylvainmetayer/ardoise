package main

// Import d'un projet depuis l'export CSV d'un autre outil (IHateMoney, Splitwise). Le fichier est converti en
// projectFile, puis passe par validateProject et ImportProject comme l'import JSON : une seule porte d'entrée.
// Formats : colonnes de l'export de IHateMoney (ihatemoney/models.py get_pretty_bills, utils.py list_of_dicts2csv) ;
// export « tableur » d'un groupe Splitwise (Date, Description, Category, Cost, Currency, une colonne par personne).

import (
	"bytes"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"math"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	maxCSVCols = maxImportMembers + 10
	maxCSVRows = maxImportBills + 1 // + l'en-tête
)

var amountRE = regexp.MustCompile(`^[+-]?(\d+(\.\d*)?|\.\d+)$`)

func ligne(line int) string { return "ligne " + strconv.Itoa(line) }

// decodeUpload reconnaît le format à son contenu (une accolade : JSON Ardoise ; sinon l'en-tête du CSV).
func decodeUpload(data []byte, filename string) (*projectFile, *importErr) {
	data = bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))
	if t := bytes.TrimSpace(data); len(t) > 0 && t[0] == '{' {
		return decodeProject(bytes.NewReader(t))
	}
	head, rows, lines, ierr := readCSV(data, ',')
	if ierr != nil {
		return nil, ierr
	}
	var f *projectFile
	switch {
	case len(head) > 5 && strings.Join(head[:5], ",") == "date,description,category,cost,currency":
		f, ierr = fromSplitwise(rows[0], rows[1:], lines[1:])
	case indexOf(head, "payer_name") >= 0 && indexOf(head, "owers") >= 0 && indexOf(head, "what") >= 0:
		f, ierr = fromIHateMoney(head, rows[1:], lines[1:])
	default:
		return nil, bad("Format de fichier non reconnu. Formats acceptés : export JSON d’Ardoise, CSV de IHateMoney, CSV de Splitwise.")
	}
	if ierr != nil {
		return nil, ierr
	}
	f.Project.Name = projectNameFromFile(filename)
	if e := validateProject(f); e != nil {
		return nil, e
	}
	return f, nil
}

// readCSV rend l'en-tête en minuscules, toutes les lignes (l'en-tête d'origine compris) et leur numéro dans le fichier.
func readCSV(data []byte, comma rune) (head []string, rows [][]string, lines []int, ierr *importErr) {
	r := csv.NewReader(bytes.NewReader(data)) // LazyQuotes reste à false
	r.Comma, r.FieldsPerRecord = comma, -1
	for {
		rec, err := r.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			var pe *csv.ParseError
			if errors.As(err, &pe) {
				return nil, nil, nil, bad("Fichier CSV illisible, à corriger près de : %s", ligne(pe.Line))
			}
			return nil, nil, nil, bad("Fichier CSV illisible, à corriger près de : %s", "?")
		}
		if len(rows) >= maxCSVRows || len(rec) > maxCSVCols {
			return nil, nil, nil, bad("Fichier CSV trop volumineux (limites : 20 000 lignes, 210 colonnes).")
		}
		line, _ := r.FieldPos(0)
		rows, lines = append(rows, rec), append(lines, line)
	}
	if len(rows) == 0 {
		return nil, nil, nil, bad("Format de fichier non reconnu. Formats acceptés : export JSON d’Ardoise, CSV de IHateMoney, CSV de Splitwise.")
	}
	head = make([]string, len(rows[0]))
	for i, h := range rows[0] {
		head[i] = strings.ToLower(strings.TrimSpace(h))
	}
	return head, rows, lines, nil
}

func indexOf(l []string, s string) int {
	for i, v := range l {
		if v == s {
			return i
		}
	}
	return -1
}

// projectNameFromFile : nom du fichier sans dossier ni extension, caractères non imprimables ôtés, 100 signes au plus.
func projectNameFromFile(name string) string {
	name = filepath.Base(strings.ReplaceAll(name, `\`, "/"))
	name = strings.TrimSuffix(name, filepath.Ext(name))
	name = strings.Map(func(r rune) rune {
		if r == '_' {
			return ' '
		}
		if !unicode.IsPrint(r) {
			return -1
		}
		return r
	}, name)
	name = strings.Join(strings.Fields(name), " ")
	if !utf8.ValidString(name) || name == "." || name == "" {
		return "Import"
	}
	if r := []rune(name); len(r) > 100 {
		name = strings.TrimSpace(string(r[:100]))
	}
	return name
}

// cell rend la colonne i de la ligne, vide si la ligne est plus courte ; une ligne plus longue que l'en-tête est refusée par l'appelant.
func cell(rec []string, i int) string {
	if i < 0 || i >= len(rec) {
		return ""
	}
	return strings.TrimSpace(rec[i])
}

func parseCents(s string) (int64, bool) {
	if !amountRE.MatchString(s) {
		return 0, false
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil || math.Abs(v) >= 1e9 {
		return 0, false
	}
	return int64(math.Round(v * 100)), true
}

// parseDay : AAAA-MM-JJ, à midi heure locale comme une dépense saisie dans l'appli.
func parseDay(s string) (int64, bool) {
	d, err := time.ParseInLocation("2006-01-02", s, time.Local)
	if err != nil {
		return 0, false
	}
	return d.Add(12 * time.Hour).Unix(), true
}

// currencyTracker garde l'unique devise du fichier ; ignore les valeurs vides et « XXX » (aucune devise chez IHateMoney).
type currencyTracker struct{ cur string }

func (c *currencyTracker) add(v string, line int) *importErr {
	v = strings.ToUpper(strings.TrimSpace(v))
	if v == "" || v == "XXX" {
		return nil
	}
	if c.cur == "" {
		c.cur = v
	} else if c.cur != v {
		return bad("Plusieurs devises dans le fichier, alors qu’Ardoise n’en gère qu’une par projet : %s", fmt.Sprintf("%s (%s, %s)", ligne(line), c.cur, v))
	}
	return nil
}

func (c *currencyTracker) set(f *projectFile) {
	if c.cur != "" {
		f.Project.Currency = &c.cur
	}
}

func newImported() *projectFile {
	f := &projectFile{Format: exportFormat, Version: exportVersion}
	f.Project.CategorySort, f.Project.PaymentModeSort = "a", "a"
	return f
}

// fromIHateMoney : une dépense par ligne. Colonnes : what, bill_type, amount, currency, date, payer_name, payer_weight, owers
// (owers : noms séparés par « , »).
func fromIHateMoney(head []string, rows [][]string, lines []int) (*projectFile, *importErr) {
	col := func(n string) int { return indexOf(head, n) }
	cWhat, cAmount, cDate, cPayer, cOwers := col("what"), col("amount"), col("date"), col("payer_name"), col("owers")
	cType, cCur, cWeight := col("bill_type"), col("currency"), col("payer_weight")
	if cAmount < 0 || cDate < 0 {
		return nil, bad("Format de fichier non reconnu. Formats acceptés : export JSON d’Ardoise, CSV de IHateMoney, CSV de Splitwise.")
	}
	f := newImported()
	ids := map[string]int64{}
	tooMany := false
	member := func(name string, w float64) int64 {
		if id, ok := ids[name]; ok {
			return id
		}
		if len(f.Members) >= maxImportMembers {
			tooMany = true // borne dès la conversion : une cellule peut porter des centaines de milliers de noms
			return 0
		}
		id := int64(len(f.Members) + 1)
		ids[name] = id
		f.Members = append(f.Members, exportMember{ID: id, Name: name, Weight: w, Activated: true})
		return id
	}
	// Les poids sont ceux des payeurs ; une personne qui n'a jamais payé pèse 1. Le premier poids rencontré l'emporte.
	for i, rec := range rows {
		if len(rec) > len(head) {
			return nil, bad("Fichier CSV illisible, à corriger près de : %s", ligne(lines[i]))
		}
		if name := cell(rec, cPayer); name != "" && cWeight >= 0 && cell(rec, cWeight) != "" {
			w, err := strconv.ParseFloat(cell(rec, cWeight), 64)
			if err != nil || !amountRE.MatchString(cell(rec, cWeight)) || w < 0 || w > 1e6 {
				return nil, bad("Poids illisible, à corriger près de : %s", ligne(lines[i]))
			}
			member(name, w)
		}
	}
	var cur currencyTracker
	var total, converted int64
	for i, rec := range rows {
		line := lines[i]
		payer := cell(rec, cPayer)
		var owers []string
		for _, o := range strings.Split(cell(rec, cOwers), ",") {
			if o = strings.TrimSpace(o); o != "" {
				owers = append(owers, o)
			}
		}
		if payer == "" || len(owers) == 0 {
			return nil, bad("Payeur ou bénéficiaires manquants, à corriger près de : %s", ligne(line))
		}
		cents, ok := parseCents(cell(rec, cAmount))
		if !ok {
			return nil, bad("Montant illisible, à corriger près de : %s", ligne(line))
		}
		ts, ok := parseDay(cell(rec, cDate))
		if !ok {
			return nil, bad("Date illisible, à corriger près de : %s", ligne(line))
		}
		if e := cur.add(cell(rec, cCur), line); e != nil {
			return nil, e
		}
		what := cell(rec, cWhat)
		if !okText(what, maxBillWhat) {
			return nil, bad("Libellé ou nom invalide ou trop long, à corriger près de : %s", ligne(line))
		}
		b := exportBill{What: what, Amount: float64(cents) / 100, Timestamp: ts, PayerID: member(payer, 1)}
		switch strings.ToLower(cell(rec, cType)) {
		case "", "expense":
		case "reimbursement":
			b.CategoryID = categoryReimburse
		default:
			return nil, bad("Type de dépense inconnu, à corriger près de : %s", ligne(line))
		}
		for _, o := range owers {
			id := member(o, 1)
			if indexInt(b.OwerIDs, id) >= 0 {
				return nil, bad("Bénéficiaire en double, à corriger près de : %s", ligne(line))
			}
			b.OwerIDs = append(b.OwerIDs, id)
		}
		if tooMany {
			return nil, bad("Export trop volumineux (limites : 200 personnes, 200 catégories, 200 moyens de paiement, 20 000 dépenses).")
		}
		f.Bills = append(f.Bills, b)
		total += cents
	}
	for _, b := range f.Bills {
		converted += int64(math.Round(b.Amount * 100))
	}
	if len(f.Bills) != len(rows) || converted != total {
		return nil, bad("La conversion ne retombe pas sur le contenu du fichier : import refusé.")
	}
	cur.set(f)
	return f, nil
}

func indexInt(l []int64, v int64) int {
	for i, x := range l {
		if x == v {
			return i
		}
	}
	return -1
}

// fromSplitwise : la colonne de chaque personne donne son solde net sur la ligne (positif : a payé de plus que sa part,
// négatif : doit). Ardoise n'a qu'un payeur par dépense et des parts proportionnelles aux poids : chaque ligne devient des
// dépenses payeur → débiteurs dont les montants sont exactement les soldes (une dépense à parts égales quand un payeur
// a plusieurs débiteurs de même montant, sinon une dépense par débiteur). Plusieurs payeurs : leurs soldes sont appariés
// aux dettes dans l'ordre des colonnes, ce qui garde les soldes finaux exacts mais n'est pas le découpage d'origine.
func fromSplitwise(head []string, rows [][]string, lines []int) (*projectFile, *importErr) {
	f := newImported()
	names := head[5:]
	for len(names) > 0 && strings.TrimSpace(names[len(names)-1]) == "" {
		names = names[:len(names)-1]
	}
	seen := map[string]bool{}
	for i, n := range names {
		if n = strings.TrimSpace(n); n == "" || seen[n] || !okText(n, 100) {
			return nil, bad("Nom de personne vide, en double ou trop long dans l’en-tête du fichier.")
		}
		seen[n] = true
		f.Members = append(f.Members, exportMember{ID: int64(i + 1), Name: n, Weight: 1, Activated: true})
	}
	cats := map[string]int64{}
	var cur currencyTracker
	want := make([]int64, len(names)) // somme des soldes du fichier, par personne
	for ri, rec := range rows {
		line := lines[ri]
		if len(rec) > len(head) {
			return nil, bad("Fichier CSV illisible, à corriger près de : %s", ligne(line))
		}
		desc := cell(rec, 1)
		empty := true
		for _, v := range rec {
			empty = empty && strings.TrimSpace(v) == ""
		}
		if empty || strings.EqualFold(desc, "Total balance") {
			continue
		}
		ts, ok := parseDay(cell(rec, 0))
		if !ok {
			return nil, bad("Date illisible, à corriger près de : %s", ligne(line))
		}
		if _, ok := parseCents(cell(rec, 3)); !ok {
			return nil, bad("Montant illisible, à corriger près de : %s", ligne(line))
		}
		if e := cur.add(cell(rec, 4), line); e != nil {
			return nil, e
		}
		if !okText(desc, maxBillWhat) {
			return nil, bad("Libellé ou nom invalide ou trop long, à corriger près de : %s", ligne(line))
		}
		bal := make([]int64, len(names))
		var sum int64
		for i := range names {
			v := cell(rec, 5+i)
			if v == "" {
				continue
			}
			c, ok := parseCents(v)
			if !ok {
				return nil, bad("Montant illisible, à corriger près de : %s", ligne(line))
			}
			bal[i], sum = c, sum+c
			want[i] += c
		}
		if sum != 0 {
			return nil, bad("Les soldes de la ligne ne s’annulent pas (arrondi de l’export ?), à corriger près de : %s", ligne(line))
		}
		category := int64(0)
		if cat := cell(rec, 2); strings.EqualFold(cat, "payment") {
			category = categoryReimburse
		} else if cat != "" {
			id, ok := cats[cat]
			if !ok {
				if len(cats) >= maxImportLabels || !okText(cat, 100) {
					return nil, bad("Libellé ou nom invalide ou trop long, à corriger près de : %s", ligne(line))
				}
				id = int64(len(cats) + 1)
				cats[cat] = id
				n := cat
				f.Categories = append(f.Categories, exportLabel{ID: id, Name: &n, Order: id})
			}
			category = id
		}
		// Apparie les créanciers aux débiteurs, dans l'ordre des colonnes.
		type due struct {
			to    int
			cents int64
		}
		owed := map[int][]due{}
		var payers []int
		left := make([]int64, len(bal))
		for i, v := range bal {
			left[i] = max(-v, 0)
		}
		d := 0
		for p, v := range bal {
			if v > 0 {
				payers = append(payers, p)
			}
			for v > 0 {
				for d < len(bal) && left[d] == 0 {
					d++
				}
				x := min(v, left[d]) // d < len(bal) : la somme des soldes est nulle
				owed[p] = append(owed[p], due{d, x})
				v, left[d] = v-x, left[d]-x
			}
		}
		add := func(p int, cents int64, to ...int) {
			b := exportBill{What: desc, Amount: float64(cents) / 100, Timestamp: ts, PayerID: int64(p + 1), CategoryID: category}
			for _, t := range to {
				b.OwerIDs = append(b.OwerIDs, int64(t+1))
			}
			if len(f.Bills) <= maxImportBills { // au-delà on ne garde rien : le refus tombe après la boucle
				f.Bills = append(f.Bills, b)
			}
		}
		for _, p := range payers {
			ds := owed[p]
			equal := len(ds) > 1
			var all int64
			var to []int
			for _, x := range ds {
				equal = equal && x.cents == ds[0].cents
				all += x.cents
				to = append(to, x.to)
			}
			if equal {
				add(p, all, to...)
				continue
			}
			for _, x := range ds {
				add(p, x.cents, x.to)
			}
		}
	}
	if len(f.Bills) > maxImportBills {
		return nil, bad("Export trop volumineux (limites : 200 personnes, 200 catégories, 200 moyens de paiement, 20 000 dépenses).")
	}
	// Contrôle : les soldes recalculés par Ardoise sur les dépenses converties égalent, au centime, la somme du fichier.
	members := make([]Member, len(f.Members))
	for i, m := range f.Members {
		members[i] = Member{ID: m.ID, Weight: 1}
	}
	bills := make([]Bill, len(f.Bills))
	for i, b := range f.Bills {
		bills[i] = Bill{Amount: b.Amount, PayerID: b.PayerID, OwerIDs: b.OwerIDs}
	}
	got := Balances(members, bills)
	for i, m := range f.Members {
		if int64(math.Round(got[m.ID]*100)) != want[i] {
			return nil, bad("La conversion ne retombe pas sur les soldes du fichier : import refusé.")
		}
	}
	cur.set(f)
	return f, nil
}

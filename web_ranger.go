package main

import (
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// Ranger par catégorie : les dépenses sans catégorie, chacune avec une proposition tirée de celles déjà rangées.

// rangerMax borne la page : le reste vient une fois ces dépenses-là rangées.
const rangerMax = 100

// labelWords : les mots d'un libellé qui disent quelque chose, sans accents, sans chiffres ni mots de liaison.
func labelWords(what string) []string {
	var out []string
	for _, w := range strings.FieldsFunc(fold(what), func(r rune) bool { return !unicode.IsLetter(r) }) {
		if len([]rune(w)) > 2 && !slices.Contains([]string{"les", "des", "une", "pour", "avec", "sur", "chez", "aux", "par", "the", "and", "for", "with", "from"}, w) && !slices.Contains(out, w) {
			out = append(out, w)
		}
	}
	return out
}

// categoryGuesser apprend des dépenses rangées, et rend la catégorie probable d'un libellé, ou 0. sure : le même libellé est
// déjà rangé là (juste 98 fois sur 100 à l'essai) ; sinon un mot commun seulement (80 fois sur 100), à relire.
// Le même libellé d'abord ; sinon un mot vu au moins deux fois et rangé quatre fois sur cinq au même endroit ;
// sinon le nom d'une catégorie écrit dans le libellé. Dans le doute, rien : une mauvaise proposition se valide sans se voir.
func categoryGuesser(bills []Bill, cats []Label) func(string) (cat int64, sure bool) {
	type votes map[int64]int
	whole, words, names := map[string]votes{}, map[string]votes{}, map[string]int64{}
	known := map[int64]bool{}
	for _, c := range cats {
		known[c.ID] = true
		if c.Name != nil {
			for _, w := range labelWords(*c.Name) {
				names[w] = c.ID
			}
		}
	}
	add := func(m map[string]votes, k string, cat int64) {
		if m[k] == nil {
			m[k] = votes{}
		}
		m[k][cat]++
	}
	for _, b := range bills {
		if !known[b.CategoryID] {
			continue // sans catégorie, remboursement, ou catégorie retirée
		}
		add(whole, strings.TrimSpace(fold(b.What)), b.CategoryID)
		for _, w := range labelWords(b.What) {
			add(words, w, b.CategoryID)
		}
	}
	top := func(v votes) (best int64, n, total int) {
		for cat, k := range v {
			total += k
			if k > n || k == n && cat < best {
				best, n = cat, k
			}
		}
		return best, n, total
	}
	return func(what string) (int64, bool) {
		if strings.TrimSpace(what) == "" {
			return 0, false // des dépenses sans nom n'ont rien en commun
		}
		if best, n, total := top(whole[strings.TrimSpace(fold(what))]); n*2 > total {
			return best, true
		}
		found, seen := int64(0), 0
		for _, w := range labelWords(what) {
			if best, n, total := top(words[w]); n > 1 && n*5 >= total*4 && n > seen {
				found, seen = best, n
			}
		}
		for _, w := range labelWords(what) {
			if found == 0 {
				found = names[w]
			}
		}
		return found, false
	}
}

// webUnsorted montre les dépenses sans catégorie. Rien n'est écrit avant l'envoi du formulaire.
func (s *server) webUnsorted(w http.ResponseWriter, r *http.Request, c wctx) error {
	pid, zero := c.page.P.ID, int64(0)
	cats, err := s.st.Labels(pid, "categories", c.page.P.CategorySort)
	if err != nil {
		return err
	}
	bills, err := s.st.Bills(pid, BillFilter{Deleted: &zero, Reverse: true})
	if err != nil {
		return err
	}
	type row struct {
		ID        int64
		What, Day string
		Amount    float64
		Guess     int64
	}
	data := struct {
		page
		Categories            []Label
		Sure, Guessed, Others []row
		Total, More           int
	}{page: c.page, Categories: cats}
	data.Title, data.Tab, data.Sub = c.page.T("Ranger par catégorie"), "depenses", true
	guess, now := categoryGuesser(bills, cats), time.Unix(s.now(), 0)
	for _, b := range bills {
		if b.CategoryID != 0 {
			continue
		}
		data.Total++
		x := row{ID: b.ID, What: b.What, Day: dayLabel(c.page, time.Unix(b.Timestamp, 0), now), Amount: b.Amount}
		cat, sure := guess(b.What)
		x.Guess = cat
		if x.What == "" {
			x.What = c.page.T("(sans libellé)")
		}
		switch {
		case sure:
			data.Sure = append(data.Sure, x)
		case cat != 0:
			data.Guessed = append(data.Guessed, x)
		default:
			data.Others = append(data.Others, x)
		}
	}
	data.More = data.Total
	for _, rows := range []*[]row{&data.Sure, &data.Guessed, &data.Others} {
		*rows = (*rows)[:min(len(*rows), rangerMax-data.Total+data.More)]
		data.More -= len(*rows)
	}
	return s.render(w, http.StatusOK, "ranger.html", data)
}

// webSortUnsorted range les dépenses dont une catégorie est choisie. Une dépense rangée ou supprimée entre-temps
// par quelqu'un d'autre est laissée telle quelle.
func (s *server) webSortUnsorted(w http.ResponseWriter, r *http.Request, c wctx) error {
	if err := r.ParseForm(); err != nil {
		return s.badForm(w, c)
	}
	defer s.lockBills(r)()
	pid, zero := c.page.P.ID, int64(0)
	cats, err := s.st.Labels(pid, "categories", "a")
	if err != nil {
		return err
	}
	bills, err := s.st.Bills(pid, BillFilter{Deleted: &zero, CategoryID: &zero})
	if err != nil {
		return err
	}
	var changed []*Bill
	for i := range bills {
		b := &bills[i]
		cat, err := strconv.ParseInt(r.PostForm.Get("cat-"+strconv.FormatInt(b.ID, 10)), 10, 64)
		if err != nil || !slices.ContainsFunc(cats, func(l Label) bool { return l.ID == cat }) {
			continue
		}
		b.CategoryID = cat
		changed = append(changed, b)
	}
	if len(changed) == 0 {
		return done(w, r, c.page.Base+"/ranger", "sorted-none")
	}
	if err := s.writeBulk(c, changed, true); err != nil {
		return err
	}
	to := c.page.Base
	if len(changed) < len(bills) {
		to += "/ranger" // il en reste
	}
	return done(w, r, to, "bulk")
}

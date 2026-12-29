package main

import (
	"encoding/json"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Une dépense en une phrase : « 32 courses hier », tapée ou dictée au clavier. Le formulaire revient rempli,
// rien n'est enregistré. Ce qui n'est pas compris reste dans le libellé, et un montant douteux reste vide.
// shortcut: des mots attendus, pas une grammaire ; à revoir si des phrases courantes tombent à côté.

const phraseMax = 300

// text garde la phrase et sa version sans accents ni majuscules, rune pour rune : un morceau trouvé dans l'une
// se retire aux deux.
type text struct {
	orig []rune
	f    string
}

func newText(s string) *text {
	t := &text{orig: []rune(s)}
	if len(t.orig) > phraseMax {
		t.orig = t.orig[:phraseMax]
	}
	folded := make([]rune, len(t.orig))
	for i, r := range t.orig {
		switch {
		case r == '’':
			r = '\''
		case unicode.IsSpace(r):
			r = ' '
		}
		folded[i], _ = utf8.DecodeRuneInString(fold(string(r)))
	}
	t.f = string(folded)
	return t
}

// cut remplace t.f[a:b] par une espace.
func (t *text) cut(a, b int) {
	ra, rb := utf8.RuneCountInString(t.f[:a]), utf8.RuneCountInString(t.f[:b])
	t.orig = slices.Concat(t.orig[:ra], []rune{' '}, t.orig[rb:])
	t.f = t.f[:a] + " " + t.f[b:]
}

const (
	numberPat  = `((?:\d{1,3}(?: \d{3})+|\d+)(?:\.\d{1,2})?)`
	weekdayPat = `(lundi|mardi|mercredi|jeudi|vendredi|samedi|dimanche|monday|tuesday|wednesday|thursday|friday|saturday|sunday)`
	monthPat   = `(janvier|fevrier|mars|avril|mai|juin|juillet|aout|septembre|octobre|novembre|decembre|january|february|march|april|may|june|july|august|september|october|november|december)`
)

var (
	eurosRe  = regexp.MustCompile(`(?:^|[ (])` + numberPat + ` ?(?:€(\d{2})?|euros?(?: (?:et )?(\d{2})(?: centimes?)?)?|eur)(?:$|[ .;!)])`)
	centsRe  = regexp.MustCompile(`(?:^| )(\d{1,2}) centimes?(?:$|[ .;!])`)
	numberRe = regexp.MustCompile(`(?:^|[ €])` + numberPat + `[.;!]?(?:$| )`)
	// Ce qui rend un montant douteux : un prix à l'unité ou par personne, la suite d'un nombre coupé, une quantité.
	multipleRe = regexp.MustCompile(`\d ?(?:x|\*|fois)(?: |$|\d)|(?:^| )x ?\d|\b(?:fois|chacune?|chaque|each|piece|l'unite|par personne|per person)\b`)
	brokenRe   = regexp.MustCompile(`^ ?(?:\d{2}(?: |$)|virgule|et demi|et quart)`)
	countedRe  = regexp.MustCompile(`(?:^| )(?:pour|a|de|sp|for|at|numero|n°) ?$`)
	unitRe     = regexp.MustCompile(`^ ?(?:%|°|(?:personnes?|pers|people|adultes?|enfants?|places|billets|tickets|menus|pizzas|parts|paquets|bouteilles|boites|go|gb|mo|kg|g|cl|l|litres?|km|h|heures?|min|minutes?|jours?|nuits?|mois|ans)\b)`)

	nearRe      = regexp.MustCompile(`\b(avant[- ]hier|hier|yesterday|aujourd'hui|today|ce)(?: (matin|midi|soir))?\b`)
	agoRe       = regexp.MustCompile(`\bil y a (\d{1,3}|une?|deux|trois) (jour|semaine)s?\b`)
	longRe      = regexp.MustCompile(`\b(?:(?:le|du|on) )?(?:` + weekdayPat + ` )?(\d{1,2})(?:er)? ` + monthPat + `(?: (\d{4}))?\b`)
	slashRe     = regexp.MustCompile(`\b(?:(?:le|du|on) )?(\d{1,2})/(\d{2})(?:/(\d{4}|\d{2}))?\b`)
	slashLeRe   = regexp.MustCompile(`\b(?:le|du|on) (\d{1,2})/(\d{1,2})(?:/(\d{4}|\d{2}))?\b`)
	weekdayRe   = regexp.MustCompile(`\b(?:(?:le|du|on) )?` + weekdayPat + `(?: (?:dernier|passe))?\b`)
	dayRe       = regexp.MustCompile(`\ble (\d{1,2})(?:er)?(?:[.;!]?(?: |$))`)
	shortYearRe = regexp.MustCompile(`^ \d{2}(?: |$)`)
	// Un jour à venir, un mois à compter, une fête : pas de date devinée.
	otherDayRe = regexp.MustCompile(`\b(?:prochaine?|suivante?|next|(?:mois|semaine|an|annee) (?:derniere?|passee?)|mardi gras|vendredi saint)\b`)

	// « pas pour Bob », « à moitié par Zoé » : personne n'est deviné.
	exceptRe = regexp.MustCompile(`\b(?:pas|sauf|sans|moitie|except|not|without|half)\b`)
	// Ce qui peut suivre un nom : la fin, un nombre, un lieu. Un autre mot peut être un nom de famille ou une personne inconnue.
	afterNameRe = regexp.MustCompile(`^[ .;!?]*(?:$|[\d€(]|(?:chez|a|au|aux|en|dans|sur|at|in|pour|avec|for|with|par|by)\b)`)

	leadRe = regexp.MustCompile(`^(?:(?:j'ai (?:paye|achete|depense)|paye|achete|depense|de la|de|du|des|a la|a|au|aux|pour|for|of) |(?:de l|d|a l)'|[ .;:!€-])`)
	tailRe = regexp.MustCompile(`(?: (?:de|du|le|a|et|pour|for)|[ .;:!€-])$`)
)

// amount retire et rend le montant : un nombre suivi d'euros d'abord, sinon le seul nombre isolé.
// Plusieurs nombres sans euros (« 2 pizzas 18 ») : vide, plutôt qu'un montant au hasard.
func (t *text) amount() (float64, bool) {
	read := func(s, cents string) (float64, bool) {
		if cents != "" && !strings.Contains(s, ".") {
			s += "." + cents
		}
		v, ok := parseAmount(s)
		return v, ok && v > 0
	}
	if multipleRe.MatchString(t.f) {
		return 0, false
	}
	if m := eurosRe.FindStringSubmatchIndex(t.f); m != nil {
		// « 20 € et 5 € », « 32 € 50 » : lequel, ou combien en tout ?
		if rest := t.f[m[1]:]; brokenRe.MatchString(rest) || eurosRe.MatchString(" "+rest) {
			return 0, false
		}
		cents := ""
		for _, g := range []int{4, 6} {
			if m[g] >= 0 {
				cents = t.f[m[g]:m[g+1]]
			}
		}
		if v, ok := read(t.f[m[2]:m[3]], cents); ok {
			t.cut(m[0], m[1])
			return v, true
		}
	}
	if m := centsRe.FindStringSubmatchIndex(t.f); m != nil {
		if v, ok := read(t.f[m[2]:m[3]], ""); ok {
			t.cut(m[0], m[1])
			return v / 100, true
		}
	}
	var found [][]int
	for from := 0; ; {
		m := numberRe.FindStringSubmatchIndex(t.f[from:])
		if m == nil {
			break
		}
		found = append(found, []int{from + m[2], from + m[3]})
		from += m[3] // l'espace qui suit peut ouvrir le nombre suivant
	}
	if len(found) != 1 {
		return 0, false
	}
	if countedRe.MatchString(t.f[:found[0][0]]) || unitRe.MatchString(t.f[found[0][1]:]) {
		return 0, false // « ciné pour 4 », « 2 menus »
	}
	v, ok := read(t.f[found[0][0]:found[0][1]], "")
	if ok {
		t.cut(found[0][0], found[0][1])
	}
	return v, ok
}

func index(pat, word string) int {
	return slices.Index(strings.Split(strings.Trim(pat, "()"), "|"), word)
}

// date retire et rend le jour de la dépense. Sans année, c'est le dernier jour passé qui porte cette date.
func (t *text) date(today time.Time) (time.Time, bool) {
	if otherDayRe.MatchString(t.f) {
		return time.Time{}, false
	}
	y, mo, d := today.Date()
	at := func(y int, m time.Month, d int) time.Time { return time.Date(y, m, d, 0, 0, 0, 0, today.Location()) }
	today = at(y, mo, d)
	group := func(m []int, i int) string {
		if m[2*i] < 0 {
			return ""
		}
		return t.f[m[2*i]:m[2*i+1]]
	}
	// past : le jour d/m, l'année écrite ou la dernière où il est passé ; faux si ce jour n'existe pas.
	past := func(day, month, year string) (time.Time, bool) {
		d, _ := strconv.Atoi(day)
		m, _ := strconv.Atoi(month)
		if year != "" {
			y, _ := strconv.Atoi(year)
			if y < 100 {
				y += 2000
			}
			v := at(y, time.Month(m), d)
			return v, v.Day() == d && v.Month() == time.Month(m) && okTimestamp(v.Unix())
		}
		for back := 0; back < 8; back++ { // huit ans : le 29 février d'avant 2100
			if v := at(y-back, time.Month(m), d); v.Day() == d && v.Month() == time.Month(m) && !v.After(today) {
				return v, true
			}
		}
		return time.Time{}, false
	}
	for _, p := range []struct {
		re   *regexp.Regexp
		read func(m []int) (time.Time, bool)
	}{
		{nearRe, func(m []int) (time.Time, bool) {
			switch group(m, 1) {
			case "hier", "yesterday":
				return today.AddDate(0, 0, -1), true
			case "ce":
				return today, group(m, 2) != "" // « ce matin », pas « ce livre »
			case "aujourd'hui", "today":
				return today, true
			}
			return today.AddDate(0, 0, -2), true
		}},
		{agoRe, func(m []int) (time.Time, bool) {
			n, err := strconv.Atoi(group(m, 1))
			if err != nil {
				n = map[string]int{"un": 1, "une": 1, "deux": 2, "trois": 3}[group(m, 1)]
			}
			if group(m, 2) == "semaine" {
				n *= 7
			}
			return today.AddDate(0, 0, -n), true
		}},
		{longRe, func(m []int) (time.Time, bool) {
			if strings.HasSuffix(t.f[:m[0]], " de ") {
				return time.Time{}, false // « lot de 6 mars »
			}
			if shortYearRe.MatchString(t.f[m[1]:]) && eurosRe.MatchString(t.f) {
				return time.Time{}, false // « 40 € le 15 août 25 » : 25 est une année, pas dite en entier
			}
			return past(group(m, 2), strconv.Itoa(index(monthPat, group(m, 3))%12+1), group(m, 4))
		}},
		{slashRe, func(m []int) (time.Time, bool) { return past(group(m, 1), group(m, 2), group(m, 3)) }},
		{slashLeRe, func(m []int) (time.Time, bool) { return past(group(m, 1), group(m, 2), group(m, 3)) }},
		{weekdayRe, func(m []int) (time.Time, bool) {
			want := (index(weekdayPat, group(m, 1)) + 1) % 7 // dimanche vaut 0 pour Go
			back := (int(today.Weekday()) - want + 7) % 7
			if back == 0 {
				back = 7 // le jour même se dit « aujourd'hui »
			}
			return today.AddDate(0, 0, -back), true
		}},
		{dayRe, func(m []int) (time.Time, bool) {
			d, _ := strconv.Atoi(group(m, 1))
			if rest := strings.TrimSpace(t.f[m[3]:]); d < 1 || d > 31 || strings.HasPrefix(rest, "€") || strings.HasPrefix(rest, "euro") {
				return time.Time{}, false
			}
			for back := 0; ; back++ { // un mois sur deux au moins a 31 jours : la boucle s'arrête
				if v := at(y, mo-time.Month(back), d); v.Day() == d && !v.After(today) {
					return v, true
				}
			}
		}},
	} {
		if m := p.re.FindStringSubmatchIndex(t.f); m != nil {
			if v, ok := p.read(m); ok {
				t.cut(m[0], m[1])
				return v, true
			}
		}
	}
	return time.Time{}, false
}

// people retire et rend le payeur (0 : pas dit) et les personnes concernées (nil : pas dit).
func (t *text) people(members []Member, me int64) (payer int64, owers map[int64]bool) {
	if exceptRe.MatchString(t.f) {
		return 0, nil
	}
	ids := map[string]int64{}
	for _, m := range members {
		n := newText(strings.TrimSpace(m.Name)).f
		if _, twice := ids[n]; twice {
			ids[n] = 0 // deux personnes du même nom : on ne choisit pas
		} else {
			ids[n] = m.ID
		}
	}
	for _, w := range []string{"moi", "me"} {
		if _, taken := ids[w]; !taken {
			ids[w] = me
		}
	}
	var names []string
	for n, id := range ids {
		if n != "" && id != 0 {
			names = append(names, regexp.QuoteMeta(n))
		}
	}
	if len(names) == 0 {
		return 0, nil
	}
	slices.SortFunc(names, func(a, b string) int { return len(b) - len(a) }) // « Jean-Paul » avant « Jean »
	who := `(?:` + strings.Join(names, "|") + `)`
	// find rend les personnes de la première tournure trouvée, et la retire. Une tournure finie par un nom
	// suivi d'un mot inconnu (« pour Bob et Chloé ») est laissée entière.
	find := func(pat string, endsWithName bool) []int64 {
		m := regexp.MustCompile(`(?:^|[ .])` + pat + `(?:$|[ .;!?])`).FindStringSubmatchIndex(t.f)
		if m == nil || endsWithName && !afterNameRe.MatchString(t.f[m[1]:]) {
			return nil
		}
		var out []int64
		for _, n := range regexp.MustCompile(who).FindAllString(t.f[m[2]:m[3]], -1) {
			out = append(out, ids[n])
		}
		t.cut(m[0], m[1])
		return out
	}
	const paid = `(?:paye|regle|avance)`
	for i, pat := range []string{`(?:(?:` + paid + `e?s?|paid) )?(?:par|by) (` + who + `)`, `(` + who + `) (?:a ` + paid + `|paid)`} {
		if ids := find(pat, i == 0); payer == 0 && ids != nil {
			payer = ids[0]
		}
	}
	list := `(` + who + `(?:(?: ?[.&+] ?| et | and )` + who + `)*)`
	owers = map[int64]bool{}
	for _, id := range find(`(?:pour|for) `+list, true) {
		owers[id] = true
	}
	// « avec Bob » : le payeur en est ; sans payeur connu, la tournure reste dans le libellé.
	if with := payer; with != 0 || me != 0 {
		if with == 0 {
			with = me
		}
		for _, id := range find(`(?:avec|with) `+list, true) {
			owers[id], owers[with] = true, true
		}
	}
	if len(owers) == 0 {
		find(`(?:pour|avec|for|with) (tous|tout le monde|everyone)`, false)
		return payer, nil
	}
	return payer, owers
}

// label rend ce qui reste, sans les petits mots des bords.
func (t *text) label() string {
	for {
		if m := leadRe.FindStringIndex(t.f); m != nil {
			t.orig, t.f = t.orig[utf8.RuneCountInString(t.f[:m[1]]):], t.f[m[1]:]
		} else if m := tailRe.FindStringIndex(t.f); m != nil {
			t.orig, t.f = t.orig[:utf8.RuneCountInString(t.f[:m[0]])], t.f[:m[0]]
		} else {
			break
		}
	}
	words := strings.Join(strings.Fields(string(t.orig)), " ")
	r, n := utf8.DecodeRuneInString(words)
	if n == 0 {
		return ""
	}
	return string(unicode.ToUpper(r)) + words[n:]
}

// phraseRead est ce qu'une phrase a donné ; un champ nul n'est pas dit, ou pas sûr.
type phraseRead struct {
	Amount *float64
	What   string
	Day    *time.Time
	Payer  int64
	Owers  map[int64]bool
}

func readPhrase(t *text, members []Member, me int64, now time.Time) (p phraseRead) {
	if day, ok := t.date(now); ok {
		p.Day = &day
	}
	p.Payer, p.Owers = t.people(members, me)
	if amount, ok := t.amount(); ok {
		p.Amount = &amount
	}
	p.What = t.label()
	return p
}

// apiPhrase : la même lecture que la page du site ; rien n'est enregistré. Seule l'appli 0.16.7 l'appelle : les suivantes
// lisent la phrase elles-mêmes (Phrase.kt), une règle changée ici se recopie là-bas.
// Un champ absent de la réponse n'a pas été trouvé dans la phrase.
func (s *server) apiPhrase(w http.ResponseWriter, r *http.Request, c apiCtx) error {
	p, ok, err := s.apiProj(w, r, c, levelParticipant)
	if !ok || err != nil {
		return err
	}
	var in struct {
		Phrase string `json:"phrase"`
	}
	if !readJSON(w, r, &in) {
		return nil
	}
	if in.Phrase = strings.TrimSpace(in.Phrase); in.Phrase == "" || utf8.RuneCountInString(in.Phrase) > phraseMax {
		apiError(w, http.StatusUnprocessableEntity, "phrase must have 1 to 300 characters")
		return nil
	}
	all, err := s.st.Members(p.ID, 0)
	if err != nil {
		return err
	}
	var linked *int64
	if c.share != nil {
		if linked, err = s.st.LinkMember(c.share.ID); err != nil {
			return err
		}
	}
	var members []Member
	var me int64
	for _, m := range all {
		if !m.Activated {
			continue
		}
		members = append(members, m)
		if linked != nil && *linked == m.ID || c.share == nil && m.UserID != nil && *m.UserID == c.uid {
			me = m.ID
		}
	}
	read := readPhrase(newText(in.Phrase), members, me, time.Unix(s.now(), 0))
	out := map[string]any{"what": read.What}
	if read.Amount != nil {
		out["amount"] = *read.Amount
	}
	if read.Day != nil {
		out["date"] = read.Day.Format("2006-01-02")
	}
	if read.Payer != 0 {
		out["payer_id"] = read.Payer
	}
	if read.Owers != nil {
		out["ower_ids"] = slices.Sorted(maps.Keys(read.Owers))
	}
	writeJSON(w, http.StatusOK, out)
	return nil
}

// webPhrase rend le formulaire d'une nouvelle dépense rempli depuis une phrase, à relire.
// POST : la phrase ne passe pas dans l'adresse, donc dans aucun journal d'accès.
func (s *server) webPhrase(w http.ResponseWriter, r *http.Request, c wctx) error {
	if err := r.ParseForm(); err != nil {
		return s.badForm(w, c)
	}
	f, err := s.newBillForm(c, nil)
	if err != nil {
		return err
	}
	s.blankBill(f)
	t := newText(strings.TrimSpace(r.PostForm.Get("phrase")))
	f.Phrase, f.Filled = string(t.orig), true
	read := readPhrase(t, f.Members, f.PayerID, time.Unix(s.now(), 0))
	if read.Day != nil {
		f.Date, f.DateSaid = read.Day.Format("2006-01-02"), true
	}
	if read.Payer != 0 {
		f.PayerID = read.Payer
	}
	if read.Owers != nil {
		f.Owers = read.Owers
	}
	if read.Amount != nil {
		f.Amount = typed(*read.Amount)
	}
	f.What = read.What
	var hints [][2]any
	if f.Hints != "" {
		if err := json.Unmarshal([]byte(f.Hints), &hints); err != nil {
			return err
		}
	}
	for _, h := range hints {
		if name, _ := h[0].(string); fold(name) == fold(f.What) {
			id, _ := h[1].(float64)
			for _, cat := range f.Categories {
				if cat.ID == int64(id) && cat.Name != nil {
					f.CategoryID, f.Guessed = cat.ID, *cat.Name
				}
			}
			break
		}
	}
	switch {
	case read.Amount == nil:
		f.Focus = "amount"
	case f.What == "":
		f.Focus = "what"
	default:
		f.Focus = "phrase-hint" // pas un champ : le clavier du téléphone cacherait ce qu'il y a à relire
	}
	s.ticketReader(w, f)
	return s.render(w, http.StatusOK, "depense.html", f)
}

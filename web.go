package main

// Interface web : pages rendues par le serveur, sans JavaScript nécessaire. L'identité vient
// d'un en-tête posé par le proxy d'authentification (ou de -dev-user sur un poste).

import (
	"bytes"
	"embed"
	"errors"
	"fmt"
	"html/template"
	"io/fs"
	"log"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"
)

//go:embed templates/*.html
var tplFS embed.FS

//go:embed static
var staticFS embed.FS

var tpl = template.Must(template.New("").Funcs(template.FuncMap{"money": money, "signed": signed}).ParseFS(tplFS, "templates/*.html"))

const (
	pageSize          = 50
	categoryReimburse = -11 // identifiant fixe de Cospend pour « Remboursement »
	cent              = 0.005
)

// money écrit un montant à la française, sans signe : 1 234,50 €.
func money(f float64) string {
	c := int64(math.Round(math.Abs(f) * 100))
	whole := strconv.FormatInt(c/100, 10)
	for i := len(whole) - 3; i > 0; i -= 3 {
		whole = whole[:i] + " " + whole[i:]
	}
	return fmt.Sprintf("%s,%02d €", whole, c%100)
}

func signed(f float64) string {
	switch {
	case f >= cent:
		return "+ " + money(f)
	case f <= -cent:
		return "− " + money(f)
	}
	return money(0)
}

func balanceClass(f float64) string {
	switch {
	case f >= cent:
		return "pos"
	case f <= -cent:
		return "neg"
	}
	return ""
}

// parseAmount accepte la virgule ou le point, et les espaces de milliers.
func parseAmount(s string) (float64, bool) {
	s = strings.NewReplacer(" ", "", " ", "", " ", "", "€", "", ",", ".").Replace(s)
	// Chiffres seuls : ParseFloat accepterait aussi « 1e3 » ou « 0x1p4 ». Au-delà d'un milliard, les soldes déborderaient.
	if strings.IndexFunc(s, func(r rune) bool { return !strings.ContainsRune("0123456789.+-", r) }) >= 0 {
		return 0, false
	}
	f, err := strconv.ParseFloat(s, 64)
	return f, err == nil && math.Abs(f) < 1e9
}

type page struct {
	Title, Lang, Tab string
	P                *Project
	Level            int
	Me               *Member
}

// shortcut: français seul, T rend sa clé ; la table anglaise arrive avec le lot 6.
func (page) T(s string) string { return s }

func (p page) Can(min int) bool { return p.Level >= min }

type wctx struct {
	uid     string
	page    page
	members []Member
}

type whandler func(w http.ResponseWriter, r *http.Request, c wctx) error

func (s *server) render(w http.ResponseWriter, status int, name string, data any) error {
	var buf bytes.Buffer
	if err := tpl.ExecuteTemplate(&buf, name, data); err != nil {
		return err
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_, err := buf.WriteTo(w)
	return err
}

func (s *server) errorPage(w http.ResponseWriter, status int, title, msg string) {
	err := s.render(w, status, "erreur.html", struct {
		page
		Message string
	}{page{Title: title, Lang: "fr"}, msg})
	if err != nil {
		log.Printf("page d'erreur : %v", err)
	}
}

func (s *server) webUser(r *http.Request) string {
	if s.userHeader != "" {
		if v := strings.TrimSpace(r.Header.Get(s.userHeader)); v != "" {
			return v
		}
	}
	return s.devUser
}

// web identifie la personne, charge le projet de l'URL et vérifie le niveau d'accès.
func (s *server) web(min int, h whandler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Security-Policy", "default-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
		w.Header().Set("Referrer-Policy", "same-origin")
		uid := s.webUser(r)
		if uid == "" {
			s.errorPage(w, http.StatusUnauthorized, "Connexion requise", "Ardoise ne sait pas qui tu es : passe par l'adresse habituelle.")
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
		c := wctx{uid: uid, page: page{Lang: "fr"}}
		var err error
		if _, seen := s.seen.Load(uid); !seen {
			if err = s.st.EnsureUser(uid); err == nil {
				s.seen.Store(uid, true)
			}
		}
		if pid := r.PathValue("pid"); err == nil && pid != "" {
			var level int
			if level, err = s.st.AccessLevel(uid, pid); err == nil {
				if level < levelViewer {
					// Même page que le projet existe ou non.
					s.errorPage(w, http.StatusNotFound, "Projet introuvable", "Ce projet n'existe pas, ou il n'est pas partagé avec toi.")
					return
				}
				if level < min {
					s.errorPage(w, http.StatusForbidden, "Action non permise", "Ton accès à ce projet ne permet pas cette action.")
					return
				}
				var p Project
				if p, err = s.st.Project(pid); err == nil {
					c.page.P, c.page.Level = &p, level
					if c.members, err = s.st.Members(pid, 0); err == nil {
						for i, m := range c.members {
							if m.UserID != nil && *m.UserID == uid {
								c.page.Me = &c.members[i]
								break
							}
						}
					}
				}
			}
		}
		if err == nil {
			err = h(w, r, c)
		}
		if err != nil {
			log.Printf("erreur interne : %v", err)
			s.errorPage(w, http.StatusInternalServerError, "Erreur", "Quelque chose a cassé de notre côté. Réessaie dans un instant.")
		}
	})
}

func (s *server) webRoutes(mux *http.ServeMux) {
	// Les formulaires s'appuient sur la session du proxy : une page d'un autre site ne doit pas pouvoir les poster.
	cop := http.NewCrossOriginProtection()
	get := func(path string, min int, h whandler) { mux.Handle("GET "+path, s.web(min, h)) }
	post := func(path string, min int, h whandler) { mux.Handle("POST "+path, cop.Handler(s.web(min, h))) }
	static, err := fs.Sub(staticFS, "static")
	if err != nil {
		panic(err)
	}
	files := http.StripPrefix("/static/", http.FileServerFS(static))
	mux.HandleFunc("GET /static/", func(w http.ResponseWriter, r *http.Request) {
		// shortcut: une heure de cache sans empreinte dans le nom ; à revoir si un style périmé gêne après une mise à jour.
		w.Header().Set("Cache-Control", "public, max-age=3600")
		files.ServeHTTP(w, r)
	})
	get("/{$}", 0, s.webHome)
	get("/projets", 0, s.webProjects)
	post("/projets", 0, s.webNewProject)
	get("/p/{pid}", levelViewer, s.webBills)
	get("/p/{pid}/soldes", levelViewer, s.webBalances)
	post("/p/{pid}/rembourser", levelParticipant, s.webReimburse)
	get("/p/{pid}/ajouter", levelParticipant, s.webBillForm)
	post("/p/{pid}/ajouter", levelParticipant, s.webSaveBill)
	get("/p/{pid}/d/{bid}", levelViewer, s.webBillForm)
	post("/p/{pid}/d/{bid}", levelParticipant, s.webSaveBill)
	post("/p/{pid}/d/{bid}/supprimer", levelParticipant, s.webDeleteBill)
	get("/p/{pid}/reglages", levelViewer, s.webSettings)
	post("/p/{pid}/membres", levelMaintainer, s.webSaveMember)
	post("/p/{pid}/moi", levelParticipant, s.webClaimMember)
	post("/p/{pid}/nom", levelAdmin, s.webRenameProject)
}

func seeOther(w http.ResponseWriter, r *http.Request, to string) error {
	http.Redirect(w, r, to, http.StatusSeeOther)
	return nil
}

func projectURL(pid string, rest string) string { return "/p/" + url.PathEscape(pid) + rest }

func (s *server) webHome(w http.ResponseWriter, r *http.Request, c wctx) error {
	if ck, err := r.Cookie("projet"); err == nil {
		pid, _ := url.QueryUnescape(ck.Value)
		if level, err := s.st.AccessLevel(c.uid, pid); err == nil && level >= levelViewer {
			return seeOther(w, r, projectURL(pid, ""))
		}
	}
	return seeOther(w, r, "/projets")
}

type projectItem struct {
	P     Project
	Mine  float64
	HasMe bool
	Class string
}

func (s *server) projectsPage(w http.ResponseWriter, c wctx, status int, errMsg string) error {
	ids, err := s.st.ProjectIDsOf(c.uid)
	if err != nil {
		return err
	}
	data := struct {
		page
		Active, Archived []projectItem
		Error            string
	}{page: c.page, Error: errMsg}
	data.Title = "Projets"
	for _, id := range ids {
		p, err := s.st.Project(id)
		if err != nil {
			return err
		}
		bal, members, err := s.balances(id)
		if err != nil {
			return err
		}
		it := projectItem{P: p}
		for _, m := range members {
			if m.UserID != nil && *m.UserID == c.uid {
				it.Mine, it.HasMe, it.Class = bal[m.ID], true, balanceClass(bal[m.ID])
				break
			}
		}
		if p.ArchivedTs != nil {
			data.Archived = append(data.Archived, it)
		} else {
			data.Active = append(data.Active, it)
		}
	}
	return s.render(w, status, "projets.html", data)
}

func (s *server) webProjects(w http.ResponseWriter, r *http.Request, c wctx) error {
	return s.projectsPage(w, c, http.StatusOK, "")
}

// slug fait d'un nom un identifiant de projet utilisable dans une URL.
func slug(name string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(name) {
		switch {
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			b.WriteRune(r)
		case b.Len() > 0 && !strings.HasSuffix(b.String(), "-"):
			b.WriteByte('-')
		}
	}
	if id := strings.Trim(b.String(), "-"); id != "" {
		return id
	}
	return "projet"
}

// newProject crée le projet sous un identifiant libre, avec les catégories et moyens de paiement par défaut.
func (s *server) newProject(uid, wantID, name string) (string, error) {
	pid := wantID
	for i := 1; ; i++ {
		if _, err := s.st.Project(pid); errors.Is(err, errNotFound) {
			break
		} else if err != nil {
			return "", err
		}
		pid = wantID + "-" + strconv.Itoa(i)
	}
	proj := Project{ID: pid, Name: name, UserID: &uid, CategorySort: "a", PaymentModeSort: "a", AutoEx: "n", LastChanged: s.now()}
	if err := s.st.SaveProject(&proj, true); err != nil {
		return "", err
	}
	for table, labels := range map[string][]Label{"categories": defaultCategories, "payment_modes": defaultPaymentModes} {
		for i, l := range labels {
			l.Order = int64(i)
			if err := s.st.AddLabel(pid, table, l); err != nil {
				return "", err
			}
		}
	}
	return pid, nil
}

func (s *server) webNewProject(w http.ResponseWriter, r *http.Request, c wctx) error {
	name := strings.TrimSpace(r.PostFormValue("name"))
	if name == "" || len(name) > 100 {
		return s.projectsPage(w, c, http.StatusUnprocessableEntity, "Donne un nom au projet (100 caractères au plus).")
	}
	pid, err := s.newProject(c.uid, slug(name), name)
	if err != nil {
		return err
	}
	// Qui crée le projet en fait partie : son solde s'affiche dès la première dépense.
	me := Member{ProjectID: pid, Name: c.uid, Weight: 1, Activated: true, UserID: &c.uid, LastChanged: s.now()}
	if err := s.st.SaveMember(&me); err != nil {
		return err
	}
	return seeOther(w, r, projectURL(pid, "/reglages"))
}

var (
	weekdays = []string{"dimanche", "lundi", "mardi", "mercredi", "jeudi", "vendredi", "samedi"}
	months   = []string{"janvier", "février", "mars", "avril", "mai", "juin", "juillet", "août", "septembre", "octobre", "novembre", "décembre"}
)

func dayLabel(t, now time.Time) string {
	y, m, d := t.Date()
	if ny, nm, nd := now.Date(); y == ny && m == nm && d == nd {
		return "Aujourd’hui"
	}
	if yy, ym, yd := now.AddDate(0, 0, -1).Date(); y == yy && m == ym && d == yd {
		return "Hier"
	}
	label := fmt.Sprintf("%s %d %s", weekdays[t.Weekday()], d, months[m-1])
	if d == 1 {
		label = fmt.Sprintf("%s 1er %s", weekdays[t.Weekday()], months[m-1])
	}
	if y != now.Year() {
		label += " " + strconv.Itoa(y)
	}
	return strings.ToUpper(label[:1]) + label[1:]
}

func weightOf(m Member) float64 {
	if m.Weight == 0 {
		return 1
	}
	return m.Weight
}

type billRow struct {
	ID                int64
	What, Meta, Share string
	Icon              string
	Amount            float64
}

type billDay struct {
	Label string
	Rows  []billRow
}

func joinNames(names []string) string {
	if len(names) < 2 {
		return strings.Join(names, "")
	}
	return strings.Join(names[:len(names)-1], ", ") + " et " + names[len(names)-1]
}

// describe dit qui a payé et pour qui, et la part de la personne connectée.
func describe(b Bill, idx map[int64]Member, active int, me *Member) (meta, share string) {
	payer := idx[b.PayerID].Name + " a payé"
	if me != nil && b.PayerID == me.ID {
		payer = "Tu as payé"
	}
	var names []string
	var total, mine float64
	activeOwers := 0
	for _, id := range b.OwerIDs {
		m, ok := idx[id]
		if !ok {
			continue
		}
		total += weightOf(m)
		if m.Activated {
			activeOwers++
		}
		if me != nil && id == me.ID {
			mine = weightOf(m)
			names = append(names, "toi")
		} else {
			names = append(names, m.Name)
		}
	}
	forWho := "pour " + joinNames(names)
	switch {
	case len(names) > 1 && activeOwers == active:
		forWho = "pour tous"
	case len(names) > 3:
		forWho = fmt.Sprintf("pour %d personnes", len(names))
	}
	if me != nil {
		share = "pas pour toi"
		if mine > 0 {
			share = "ta part " + money(b.Amount*mine/total)
		}
	}
	return payer + ", " + forWho, share
}

func (s *server) webBills(w http.ResponseWriter, r *http.Request, c wctx) error {
	pid := c.page.P.ID
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	pg, _ := strconv.ParseInt(r.URL.Query().Get("page"), 10, 64)
	if pg < 0 {
		pg = 0
	}
	zero := int64(0)
	bills, err := s.st.Bills(pid, BillFilter{Deleted: &zero, Search: q, Reverse: true, Limit: pageSize + 1, Offset: pg * pageSize})
	if err != nil {
		return err
	}
	data := struct {
		page
		HasMembers          bool
		Mine                float64
		MineWord, MineClass string
		Query, Prev, Next   string
		Days                []billDay
	}{page: c.page, HasMembers: len(c.members) > 0, Query: q}
	data.Title, data.Tab = c.page.P.Name, "depenses"
	link := func(n int64) string {
		v := url.Values{}
		if q != "" {
			v.Set("q", q)
		}
		if n > 0 {
			v.Set("page", strconv.FormatInt(n, 10))
		}
		if len(v) == 0 {
			return projectURL(pid, "")
		}
		return projectURL(pid, "?"+v.Encode())
	}
	if len(bills) > pageSize {
		bills, data.Next = bills[:pageSize], link(pg+1)
	}
	if pg > 0 {
		data.Prev = link(pg - 1)
	}
	idx, active := map[int64]Member{}, 0
	for _, m := range c.members {
		idx[m.ID] = m
		if m.Activated {
			active++
		}
	}
	icons := map[[2]int64]string{{0, categoryReimburse}: "💰"}
	for kind, table := range []string{"categories", "payment_modes"} {
		labels, err := s.st.Labels(pid, table, "a")
		if err != nil {
			return err
		}
		for _, l := range labels {
			if l.Icon != nil {
				icons[[2]int64{int64(kind), l.ID}] = *l.Icon
			}
		}
	}
	now := time.Unix(s.now(), 0)
	for _, b := range bills {
		label := dayLabel(time.Unix(b.Timestamp, 0), now)
		if n := len(data.Days); n == 0 || data.Days[n-1].Label != label {
			data.Days = append(data.Days, billDay{Label: label})
		}
		row := billRow{ID: b.ID, What: b.What, Amount: b.Amount}
		if row.What == "" {
			row.What = "(sans libellé)"
		}
		row.Meta, row.Share = describe(b, idx, active, c.page.Me)
		row.Icon = icons[[2]int64{0, b.CategoryID}]
		if row.Icon == "" {
			row.Icon = icons[[2]int64{1, b.PaymentModeID}]
		}
		if row.Icon == "" {
			for _, r := range row.What {
				row.Icon = strings.ToUpper(string(r))
				break
			}
		}
		d := &data.Days[len(data.Days)-1]
		d.Rows = append(d.Rows, row)
	}
	if c.page.Me != nil {
		bal, _, err := s.balances(pid)
		if err != nil {
			return err
		}
		data.Mine, data.MineClass = bal[c.page.Me.ID], balanceClass(bal[c.page.Me.ID])
		data.MineWord = map[string]string{"pos": "On te doit", "neg": "Tu dois", "": "Tu es à jour"}[data.MineClass]
	}
	// Échappé : un identifiant de projet peut porter des lettres accentuées, qu'un cookie n'accepte pas.
	http.SetCookie(w, &http.Cookie{Name: "projet", Value: url.QueryEscape(pid), Path: "/", MaxAge: 365 * 24 * 3600, HttpOnly: true, SameSite: http.SameSiteLaxMode})
	return s.render(w, http.StatusOK, "depenses.html", data)
}

type boardRow struct {
	Name, Word, Class string
	Balance           float64
}

type planRow struct {
	From, To         int64
	FromName, ToName string
	Amount           float64
	Raw              string
}

func (s *server) webBalances(w http.ResponseWriter, r *http.Request, c wctx) error {
	bal, members, err := s.balances(c.page.P.ID)
	if err != nil {
		return err
	}
	data := struct {
		page
		HasMembers bool
		Rows       []boardRow
		Plan       []planRow
	}{page: c.page, HasMembers: len(members) > 0}
	data.Title, data.Tab = c.page.P.Name, "soldes"
	idx, order := map[int64]Member{}, make([]int64, 0, len(members))
	for _, m := range members {
		idx[m.ID] = m
		order = append(order, m.ID)
		class := balanceClass(bal[m.ID])
		if !m.Activated && class == "" {
			continue
		}
		row := boardRow{Name: m.Name, Class: class, Balance: bal[m.ID]}
		row.Word = map[string]string{"pos": "reçoit", "neg": "doit", "": "à jour"}[class]
		if c.page.Me != nil && m.ID == c.page.Me.ID {
			row.Name += " (toi)"
		}
		data.Rows = append(data.Rows, row)
	}
	for _, t := range Settle(bal, order) {
		amount := math.Round(t.Amount*100) / 100
		if amount < 0.01 {
			continue // bruit de calcul : personne ne rembourse moins d'un centime
		}
		data.Plan = append(data.Plan, planRow{From: t.From, To: t.To, FromName: idx[t.From].Name, ToName: idx[t.To].Name,
			Amount: amount, Raw: strconv.FormatFloat(amount, 'f', 2, 64)})
	}
	return s.render(w, http.StatusOK, "soldes.html", data)
}

func memberByID(members []Member, id int64) (Member, bool) {
	for _, m := range members {
		if m.ID == id {
			return m, true
		}
	}
	return Member{}, false
}

func (s *server) webReimburse(w http.ResponseWriter, r *http.Request, c wctx) error {
	fromID, _ := strconv.ParseInt(r.PostFormValue("from"), 10, 64)
	toID, _ := strconv.ParseInt(r.PostFormValue("to"), 10, 64)
	from, ok1 := memberByID(c.members, fromID)
	to, ok2 := memberByID(c.members, toID)
	amount, ok3 := parseAmount(r.PostFormValue("amount"))
	if !ok1 || !ok2 || !ok3 || amount <= 0 || fromID == toID {
		s.errorPage(w, http.StatusBadRequest, "Remboursement refusé", "Ce remboursement n'est pas valide. Reviens aux soldes et réessaie.")
		return nil
	}
	now := s.now()
	b := Bill{ProjectID: c.page.P.ID, What: from.Name + " → " + to.Name, Amount: math.Round(amount*100) / 100, Timestamp: now,
		PayerID: from.ID, CategoryID: categoryReimburse, PaymentMode: "n", Repeat: "n", RepeatFreq: 1, LastChanged: now}
	if err := s.st.SaveBill(&b, []int64{to.ID}); err != nil {
		return err
	}
	return seeOther(w, r, projectURL(c.page.P.ID, "/soldes"))
}

type option struct{ Value, Label string }

var repeats = []option{{"n", "Jamais"}, {"d", "Chaque jour"}, {"w", "Chaque semaine"}, {"b", "Toutes les deux semaines"},
	{"s", "Le 1er et le 15 du mois"}, {"m", "Chaque mois"}, {"y", "Chaque année"}}

type billForm struct {
	page
	Bill                               *Bill // nil : création
	Action                             string
	Amount, What, Date, Comment        string
	Split, Repeat                      string
	PayerID, CategoryID, PaymentModeID int64
	Owers                              map[int64]bool
	Parts                              map[int64]string
	Members                            []Member
	Categories, PaymentModes           []Label
	Repeats                            []option
	Errors                             map[string]string
}

// newBillForm prépare le formulaire : membres actifs (plus ceux de la dépense), catégories, moyens de paiement.
func (s *server) newBillForm(c wctx, b *Bill) (*billForm, error) {
	pid := c.page.P.ID
	f := &billForm{page: c.page, Bill: b, Action: projectURL(pid, "/ajouter"), Split: "parts", Repeat: "n",
		Owers: map[int64]bool{}, Parts: map[int64]string{}, Repeats: repeats, Errors: map[string]string{}}
	f.Title, f.Tab = "Nouvelle dépense", "depenses"
	var err error
	if f.Categories, err = s.st.Labels(pid, "categories", c.page.P.CategorySort); err != nil {
		return nil, err
	}
	if f.PaymentModes, err = s.st.Labels(pid, "payment_modes", c.page.P.PaymentModeSort); err != nil {
		return nil, err
	}
	f.Categories = append(f.Categories, Label{ID: categoryReimburse, Name: sp("Remboursement")})
	inBill := map[int64]bool{}
	if b != nil {
		keep := func(list []Label, id int64, name string) []Label {
			for _, l := range list {
				if l.ID == id || id == 0 {
					return list
				}
			}
			return append(list, Label{ID: id, Name: sp(name)})
		}
		f.Categories = keep(f.Categories, b.CategoryID, "Catégorie d’origine")
		f.PaymentModes = keep(f.PaymentModes, b.PaymentModeID, "Moyen d’origine")
		inBill[b.PayerID] = true
		for _, id := range b.OwerIDs {
			inBill[id] = true
		}
	}
	for _, m := range c.members {
		if m.Activated || inBill[m.ID] {
			f.Members = append(f.Members, m)
		}
	}
	return f, nil
}

func (s *server) loadBill(w http.ResponseWriter, r *http.Request, c wctx) (*Bill, error) {
	if r.PathValue("bid") == "" {
		return nil, nil
	}
	b, err := s.st.Bill(c.page.P.ID, pathID(r, "bid"))
	if err == nil && b.Deleted != 0 {
		err = errNotFound
	}
	if errors.Is(err, errNotFound) {
		s.errorPage(w, http.StatusNotFound, "Dépense introuvable", "Cette dépense n'existe pas ou plus.")
		return nil, errNotFound
	}
	return &b, err
}

func (s *server) webBillForm(w http.ResponseWriter, r *http.Request, c wctx) error {
	b, err := s.loadBill(w, r, c)
	if errors.Is(err, errNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	f, err := s.newBillForm(c, b)
	if err != nil {
		return err
	}
	if b == nil {
		f.Date = time.Unix(s.now(), 0).Format("2006-01-02")
		if c.page.Me != nil {
			f.PayerID = c.page.Me.ID
		}
		for _, m := range f.Members {
			f.Owers[m.ID] = true
		}
	} else {
		f.Title, f.Action = "Modifier la dépense", projectURL(c.page.P.ID, "/d/"+strconv.FormatInt(b.ID, 10))
		f.Amount = strings.Replace(strconv.FormatFloat(b.Amount, 'f', -1, 64), ".", ",", 1)
		f.What, f.Comment, f.Repeat = b.What, b.Comment, b.Repeat
		f.Date = time.Unix(b.Timestamp, 0).Format("2006-01-02")
		f.PayerID, f.CategoryID, f.PaymentModeID = b.PayerID, b.CategoryID, b.PaymentModeID
		for _, id := range b.OwerIDs {
			f.Owers[id] = true
		}
	}
	return s.render(w, http.StatusOK, "depense.html", f)
}

func (s *server) webSaveBill(w http.ResponseWriter, r *http.Request, c wctx) error {
	old, err := s.loadBill(w, r, c)
	if errors.Is(err, errNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	f, err := s.newBillForm(c, old)
	if err != nil {
		return err
	}
	if err := r.ParseForm(); err != nil {
		s.errorPage(w, http.StatusBadRequest, "Formulaire illisible", "Le formulaire envoyé est trop gros ou abîmé.")
		return nil
	}
	pid, form, now := c.page.P.ID, r.PostForm, s.now()
	f.Amount, f.What, f.Date = strings.TrimSpace(form.Get("amount")), strings.TrimSpace(form.Get("what")), form.Get("date")
	f.Comment, f.Repeat = strings.TrimSpace(form.Get("comment")), form.Get("repeat")
	f.PayerID, _ = strconv.ParseInt(form.Get("payer"), 10, 64)
	f.CategoryID, _ = strconv.ParseInt(form.Get("cat"), 10, 64)
	f.PaymentModeID, _ = strconv.ParseInt(form.Get("pm"), 10, 64)
	if old != nil {
		f.Title, f.Action = "Modifier la dépense", projectURL(pid, "/d/"+strconv.FormatInt(old.ID, 10))
	} else if v := form.Get("split"); v == "montants" || v == "perso" {
		f.Split = v
	}

	allowed := map[int64]bool{}
	for _, m := range f.Members {
		allowed[m.ID] = true
	}
	var owers []int64
	for _, v := range form["for"] {
		if id, err := strconv.ParseInt(v, 10, 64); err == nil && allowed[id] && !f.Owers[id] {
			f.Owers[id] = true
			owers = append(owers, id)
		}
	}
	amount, okAmount := parseAmount(f.Amount)
	amount = math.Round(amount*100) / 100
	if !okAmount || amount <= 0 {
		f.Errors["amount"] = "Écris un montant plus grand que zéro, par exemple 12,50."
	}
	if f.What == "" {
		f.Errors["what"] = "Écris ce que c’est : « courses », « essence »…"
	} else if len([]rune(f.What)) > 300 {
		f.Errors["what"] = "Ce libellé est trop long (300 caractères au plus)."
	}
	if len([]rune(f.Comment)) > 1000 {
		f.Errors["comment"] = "Ce commentaire est trop long (1 000 caractères au plus)."
	}
	if !allowed[f.PayerID] {
		f.Errors["payer"] = "Choisis qui a payé."
	}
	if len(f.Repeat) != 1 || !strings.Contains(frequencies, f.Repeat) {
		f.Repeat = "n"
	}
	day, err := time.ParseInLocation("2006-01-02", f.Date, time.Local)
	if err != nil {
		f.Errors["date"] = "Cette date n’est pas lisible."
	}

	// Parts saisies par personne, pour les répartitions « montants » et « perso ».
	parts, sum := map[int64]float64{}, 0.0
	for _, m := range f.Members {
		raw := strings.TrimSpace(form.Get("part-" + strconv.FormatInt(m.ID, 10)))
		f.Parts[m.ID] = raw
		if raw == "" || f.Split == "parts" {
			continue
		}
		v, ok := parseAmount(raw)
		if !ok || v < 0 {
			f.Errors["parts"] = "Le montant de " + m.Name + " n’est pas lisible."
			continue
		}
		parts[m.ID] = v
		sum += v
	}
	rest := amount - sum
	switch {
	case f.Errors["parts"] != "" || !okAmount:
	case f.Split == "montants" && math.Abs(rest) >= cent:
		f.Errors["parts"] = "Les montants par personne font " + money(sum) + ", pas " + money(amount) + "."
	case f.Split == "perso" && rest <= -cent:
		f.Errors["parts"] = "Les parts perso font " + money(sum) + ", plus que le montant."
	}
	if f.Split != "montants" && len(owers) == 0 && (f.Split == "parts" || rest >= cent) {
		f.Errors["for"] = "Coche au moins une personne."
	}
	if len(f.Errors) > 0 {
		return s.render(w, http.StatusUnprocessableEntity, "depense.html", f)
	}

	// Midi : la date reste la même quel que soit le fuseau du client qui la relira.
	ts := day.Add(12 * time.Hour).Unix()
	if day.Format("2006-01-02") == time.Unix(now, 0).Format("2006-01-02") {
		ts = now
	}
	b := Bill{ProjectID: pid, Repeat: f.Repeat, RepeatFreq: 1}
	if old != nil {
		b = *old
		b.Repeat = f.Repeat
		if time.Unix(old.Timestamp, 0).Format("2006-01-02") == f.Date {
			ts = old.Timestamp
		}
	}
	b.What, b.Comment, b.Timestamp, b.PayerID, b.CategoryID, b.LastChanged = f.What, f.Comment, ts, f.PayerID, f.CategoryID, now
	if old == nil || old.PaymentModeID != f.PaymentModeID {
		b.PaymentModeID, b.PaymentMode = f.PaymentModeID, "n"
	}
	for _, m := range f.PaymentModes {
		if m.ID == f.PaymentModeID && m.OldID != nil && *m.OldID != "" {
			b.PaymentMode = *m.OldID
		}
	}
	save := func(amount float64, owers []int64, suffix string) error {
		nb := b
		nb.Amount, nb.What = amount, b.What+suffix
		return s.st.SaveBill(&nb, owers)
	}
	// shortcut: les répartitions « montants » et « perso » créent plusieurs dépenses simples, comme le web de
	// Cospend, sans transaction commune : une panne au milieu en laisse une partie. À regrouper si ça arrive.
	if f.Split != "parts" {
		for _, m := range f.Members {
			if v := parts[m.ID]; v >= cent {
				if err := save(v, []int64{m.ID}, " ("+m.Name+")"); err != nil {
					return err
				}
			}
		}
	}
	if f.Split == "parts" {
		err = save(amount, owers, "")
	} else if f.Split == "perso" && rest >= cent {
		err = save(rest, owers, "")
	}
	if err != nil {
		return err
	}
	return seeOther(w, r, projectURL(pid, ""))
}

func (s *server) webDeleteBill(w http.ResponseWriter, r *http.Request, c wctx) error {
	if c.page.P.DeletionDisabled {
		s.errorPage(w, http.StatusForbidden, "Suppression désactivée", "Ce projet n'autorise pas la suppression des dépenses.")
		return nil
	}
	b, err := s.loadBill(w, r, c)
	if errors.Is(err, errNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	b.Deleted, b.LastChanged = 1, s.now()
	if err := s.st.SaveBill(b, nil); err != nil {
		return err
	}
	return seeOther(w, r, projectURL(c.page.P.ID, ""))
}

func (s *server) settingsPage(w http.ResponseWriter, c wctx, status int, errMsg string) error {
	data := struct {
		page
		Members []Member
		Error   string
	}{page: c.page, Members: c.members, Error: errMsg}
	data.Title, data.Tab = c.page.P.Name, "reglages"
	return s.render(w, status, "reglages.html", data)
}

func (s *server) webSettings(w http.ResponseWriter, r *http.Request, c wctx) error {
	return s.settingsPage(w, c, http.StatusOK, "")
}

func (s *server) webSaveMember(w http.ResponseWriter, r *http.Request, c wctx) error {
	id, _ := strconv.ParseInt(r.PostFormValue("id"), 10, 64)
	m := Member{ProjectID: c.page.P.ID}
	if id != 0 {
		var ok bool
		if m, ok = memberByID(c.members, id); !ok {
			return s.settingsPage(w, c, http.StatusNotFound, "Cette personne n’est plus dans le projet.")
		}
	}
	name := strings.TrimSpace(r.PostFormValue("name"))
	weight, okWeight := parseAmount(r.PostFormValue("weight"))
	for _, o := range c.members {
		if o.Name == name && o.ID != id {
			return s.settingsPage(w, c, http.StatusUnprocessableEntity, "Il y a déjà « "+name+" » dans ce projet.")
		}
	}
	switch {
	case name == "" || len(name) > 100 || strings.Contains(name, "/"):
		return s.settingsPage(w, c, http.StatusUnprocessableEntity, "Le nom est vide, trop long ou contient une barre oblique.")
	case !okWeight || weight <= 0:
		return s.settingsPage(w, c, http.StatusUnprocessableEntity, "Les parts de "+name+" doivent être un nombre plus grand que zéro.")
	}
	m.Name, m.Weight, m.Activated, m.LastChanged = name, weight, r.PostFormValue("activated") == "1", s.now()
	if err := s.st.SaveMember(&m); err != nil {
		return err
	}
	return seeOther(w, r, projectURL(c.page.P.ID, "/reglages"))
}

// webClaimMember relie une personne du projet au compte connecté, si ni l'un ni l'autre n'est déjà lié.
func (s *server) webClaimMember(w http.ResponseWriter, r *http.Request, c wctx) error {
	id, _ := strconv.ParseInt(r.PostFormValue("id"), 10, 64)
	m, ok := memberByID(c.members, id)
	if !ok || m.UserID != nil || c.page.Me != nil {
		return s.settingsPage(w, c, http.StatusUnprocessableEntity, "Cette personne est déjà liée à un compte, ou ton compte l’est déjà.")
	}
	m.UserID, m.LastChanged = &c.uid, s.now()
	if err := s.st.SaveMember(&m); err != nil {
		return err
	}
	return seeOther(w, r, projectURL(c.page.P.ID, "/reglages"))
}

func (s *server) webRenameProject(w http.ResponseWriter, r *http.Request, c wctx) error {
	name := strings.TrimSpace(r.PostFormValue("name"))
	if name == "" || len(name) > 100 {
		return s.settingsPage(w, c, http.StatusUnprocessableEntity, "Donne un nom au projet (100 caractères au plus).")
	}
	p := *c.page.P
	p.Name, p.LastChanged = name, s.now()
	if err := s.st.SaveProject(&p, false); err != nil {
		return err
	}
	return seeOther(w, r, projectURL(p.ID, "/reglages"))
}

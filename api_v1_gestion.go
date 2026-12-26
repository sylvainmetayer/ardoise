package main

import (
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"net/url"
	"sort"
	"strings"
)

// La gestion d'un projet par l'API de l'appli : créer un projet, ses personnes, ses liens d'invité, ses
// plafonds. Les mêmes règles que les pages du site (web.go) ; les routes Cospend (compat.go) ne changent pas.
// Partager un projet avec un autre compte et changer un niveau d'accès restent sur le site, derrière le SSO.

// readJSON lit le corps d'une demande. Faux : la réponse est déjà écrite.
func readJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	return readJSONMax(w, r, v, apiBodyMax)
}

func readJSONMax(w http.ResponseWriter, r *http.Request, v any, limit int64) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		var big *http.MaxBytesError
		if errors.As(err, &big) {
			apiError(w, http.StatusRequestEntityTooLarge, "the body is too large")
		} else {
			apiError(w, http.StatusBadRequest, "the body must be a JSON object with the documented fields")
		}
		return false
	}
	return true
}

// apiMember : un invité n'a pas à connaître les identifiants de compte.
func apiMember(m Member, guest bool) map[string]any {
	row := map[string]any{"id": m.ID, "name": m.Name, "weight": m.Weight, "activated": m.Activated,
		"color": m.Color, "last_changed": m.LastChanged}
	if !guest {
		row["user_id"] = m.UserID
	}
	return row
}

// apiActor : le nom de l'appelant dans le journal.
func (s *server) apiActor(c apiCtx, pid string) (string, error) {
	pc, err := s.apiPctx(c, pid)
	if pc.uid != "" {
		return pc.uid, err
	}
	return pc.actor, err
}

func (s *server) apiNewProject(w http.ResponseWriter, r *http.Request, c apiCtx) error {
	if c.share != nil {
		apiError(w, http.StatusForbidden, "a guest link cannot create a project")
		return nil
	}
	var in struct {
		Name string `json:"name"`
	}
	if !readJSON(w, r, &in) {
		return nil
	}
	name := strings.TrimSpace(in.Name)
	if name == "" || len(name) > 100 {
		apiError(w, http.StatusUnprocessableEntity, "name must have 1 to 100 characters")
		return nil
	}
	pid, err := s.newProject(c.uid, slug(name), name)
	if err != nil {
		return err
	}
	// Qui crée le projet en fait partie, comme sur le site.
	me := Member{ProjectID: pid, Name: c.uid, Weight: 1, Activated: true, UserID: &c.uid, LastChanged: s.now()}
	if err := s.st.SaveMember(&me); err != nil {
		return err
	}
	p, err := s.st.Project(pid)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusCreated, apiProject(p, levelAdmin))
	return nil
}

// apiSaveMember ajoute une personne (POST) ou la modifie (PATCH : seuls les champs envoyés changent).
func (s *server) apiSaveMember(w http.ResponseWriter, r *http.Request, c apiCtx) error {
	p, ok, err := s.apiProj(w, r, c, levelMaintainer)
	if !ok || err != nil {
		return err
	}
	members, err := s.st.Members(p.ID, 0)
	if err != nil {
		return err
	}
	create := r.Method == http.MethodPost
	m := Member{ProjectID: p.ID, Weight: 1, Activated: true}
	if !create {
		if m, ok = memberByID(members, pathID(r, "mid")); !ok {
			apiError(w, http.StatusNotFound, "person not found")
			return nil
		}
	}
	var in struct {
		Name      *string  `json:"name"`
		Weight    *float64 `json:"weight"`
		Activated *bool    `json:"activated"`
	}
	if !readJSON(w, r, &in) {
		return nil
	}
	if in.Name != nil || create {
		if in.Name == nil {
			in.Name = new(string)
		}
		m.Name = strings.TrimSpace(*in.Name)
		if m.Name == "" || len(m.Name) > 100 || strings.Contains(m.Name, "/") {
			apiError(w, http.StatusUnprocessableEntity, "name must have 1 to 100 characters and no slash")
			return nil
		}
		for _, o := range members {
			if o.Name == m.Name && o.ID != m.ID {
				apiError(w, http.StatusConflict, "there is already a person with this name in the project")
				return nil
			}
		}
	}
	if in.Weight != nil {
		if m.Weight = *in.Weight; math.IsNaN(m.Weight) || m.Weight <= 0 || m.Weight > 1000 {
			apiError(w, http.StatusUnprocessableEntity, "weight must be greater than zero, 1000 at most")
			return nil
		}
	}
	if in.Activated != nil {
		m.Activated = *in.Activated
	}
	m.LastChanged = s.now()
	if err := s.st.SaveMember(&m); err != nil {
		return err
	}
	who, err := s.apiActor(c, p.ID)
	if err != nil {
		return err
	}
	s.record(&p, who, "member", m.Name, 0, false)
	status := http.StatusOK
	if create {
		status = http.StatusCreated
	}
	writeJSON(w, status, apiMember(m, c.share != nil))
	return nil
}

// apiSaveLabel ajoute une catégorie ou un moyen de paiement (POST), ou le change (PATCH : seuls les champs envoyés changent).
func (s *server) apiSaveLabel(table string) func(http.ResponseWriter, *http.Request, apiCtx) error {
	return func(w http.ResponseWriter, r *http.Request, c apiCtx) error {
		p, ok, err := s.apiProj(w, r, c, levelMaintainer)
		if !ok || err != nil {
			return err
		}
		var in struct {
			Name *string `json:"name"`
			Icon *string `json:"icon"`
		}
		if !readJSON(w, r, &in) {
			return nil
		}
		var id int64
		var name, icon string
		status := http.StatusCreated
		if r.Method == http.MethodPatch {
			id, status = pathID(r, "lid"), http.StatusOK
			l, err := s.labelByID(p.ID, table, id)
			if errors.Is(err, errNotFound) {
				apiError(w, http.StatusNotFound, "not found in this project")
				return nil
			} else if err != nil {
				return err
			}
			if l.Name != nil {
				name = *l.Name
			}
			if l.Icon != nil {
				icon = *l.Icon
			}
		}
		if in.Name != nil {
			name = strings.TrimSpace(*in.Name)
		}
		if in.Icon != nil {
			icon = strings.TrimSpace(*in.Icon)
		}
		err = s.st.SaveLabel(p.ID, table, id, name, icon, s.now())
		switch {
		case errors.Is(err, errLabelInvalid):
			apiError(w, http.StatusUnprocessableEntity, "name must have 1 to 100 characters, icon 8 at most")
			return nil
		case errors.Is(err, errLabelTaken):
			apiError(w, http.StatusConflict, "this name is already in the list")
			return nil
		case errors.Is(err, errLabelFull):
			apiError(w, http.StatusUnprocessableEntity, "this list is full")
			return nil
		case errors.Is(err, errNotFound):
			apiError(w, http.StatusNotFound, "not found in this project")
			return nil
		case err != nil:
			return err
		}
		labels, err := s.st.Labels(p.ID, table, "m")
		if err != nil {
			return err
		}
		for _, l := range labels { // un nom ajouté est seul de son nom dans la liste
			if l.ID == id || id == 0 && l.Name != nil && *l.Name == name {
				writeJSON(w, status, apiLabels([]Label{l})[0])
				return nil
			}
		}
		return errNotFound
	}
}

func (s *server) labelByID(pid, table string, id int64) (Label, error) {
	labels, err := s.st.Labels(pid, table, "m")
	if err != nil {
		return Label{}, err
	}
	for _, l := range labels {
		if l.ID == id {
			return l, nil
		}
	}
	return Label{}, errNotFound
}

// apiDeleteLabel : les dépenses de la ligne retirée restent, sans catégorie ou sans moyen de paiement.
func (s *server) apiDeleteLabel(table string) func(http.ResponseWriter, *http.Request, apiCtx) error {
	return func(w http.ResponseWriter, r *http.Request, c apiCtx) error {
		p, ok, err := s.apiProj(w, r, c, levelMaintainer)
		if !ok || err != nil {
			return err
		}
		if _, err := s.st.DeleteLabel(p.ID, table, pathID(r, "lid"), s.now()); err != nil {
			return err
		}
		w.WriteHeader(http.StatusNoContent) // retiré, ou il n'existait déjà plus
		return nil
	}
}

func (s *server) apiLink(l Link) map[string]any {
	return map[string]any{"id": l.ID, "label": l.Label, "access_level": l.Level, "member_id": l.MemberID,
		"has_password": l.HasPw, "url": s.publicURL + "/i/" + url.PathEscape(l.Token)}
}

// apiLinks : les liens d'invité, avec leur adresse. Aux administrateurs du projet seulement : qui lit
// l'adresse entre dans le projet.
func (s *server) apiLinks(w http.ResponseWriter, r *http.Request, c apiCtx) error {
	p, ok, err := s.apiProj(w, r, c, levelAdmin)
	if !ok || err != nil {
		return err
	}
	links, err := s.st.Links(p.ID)
	if err != nil {
		return err
	}
	out := make([]map[string]any, 0, len(links))
	for _, l := range links {
		out = append(out, s.apiLink(l))
	}
	writeJSON(w, http.StatusOK, out)
	return nil
}

func (s *server) apiNewLink(w http.ResponseWriter, r *http.Request, c apiCtx) error {
	p, ok, err := s.apiProj(w, r, c, levelAdmin)
	if !ok || err != nil {
		return err
	}
	var in struct {
		MemberID    int64  `json:"member_id"`
		AccessLevel int    `json:"access_level"`
		Label       string `json:"label"`
	}
	if !readJSON(w, r, &in) {
		return nil
	}
	members, err := s.st.Members(p.ID, 0)
	if err != nil {
		return err
	}
	label := strings.TrimSpace(in.Label)
	m, ok := memberByID(members, in.MemberID)
	if !ok || len(label) > 100 || (in.AccessLevel != levelViewer && in.AccessLevel != levelParticipant) {
		apiError(w, http.StatusUnprocessableEntity, "member_id must be a person of the project, access_level 1 (read) or 2 (add expenses), label 100 characters at most")
		return nil
	}
	if label == "" {
		label = m.Name
	}
	if err := s.st.NewLink(p.ID, label, in.AccessLevel, &m.ID); err != nil {
		return err
	}
	links, err := s.st.Links(p.ID)
	if err != nil || len(links) == 0 {
		return errors.Join(err, errNotFound)
	}
	who, err := s.apiActor(c, p.ID)
	if err != nil {
		return err
	}
	s.record(&p, who, "linkadd", label, 0, false)
	writeJSON(w, http.StatusCreated, s.apiLink(links[len(links)-1])) // triés par identifiant : le dernier créé
	return nil
}

func (s *server) apiDeleteLink(w http.ResponseWriter, r *http.Request, c apiCtx) error {
	p, ok, err := s.apiProj(w, r, c, levelAdmin)
	if !ok || err != nil {
		return err
	}
	links, err := s.st.Links(p.ID)
	if err != nil {
		return err
	}
	members, err := s.st.Members(p.ID, 0)
	if err != nil {
		return err
	}
	for _, l := range links {
		if l.ID != pathID(r, "lid") {
			continue
		}
		// Le journal garde le nom de la personne du lien, jamais le jeton.
		what := l.Label
		if l.MemberID != nil {
			if m, ok := memberByID(members, *l.MemberID); ok {
				what = m.Name
			}
		}
		if err := s.st.DeleteShare(p.ID, l.ID); err != nil {
			return err
		}
		who, err := s.apiActor(c, p.ID)
		if err != nil {
			return err
		}
		s.record(&p, who, "linkdel", what, 0, false)
	}
	w.WriteHeader(http.StatusNoContent) // retiré, ou il n'existait déjà plus
	return nil
}

// apiBudgets : le plafond mensuel de chaque catégorie qui en a un.
func (s *server) apiBudgets(w http.ResponseWriter, r *http.Request, c apiCtx) error {
	p, ok, err := s.apiProj(w, r, c, levelViewer)
	if !ok || err != nil {
		return err
	}
	return s.writeBudgets(w, p.ID)
}

func (s *server) writeBudgets(w http.ResponseWriter, pid string) error {
	caps, err := s.st.Budgets(pid)
	if err != nil {
		return err
	}
	out := make([]map[string]any, 0, len(caps))
	for id, a := range caps {
		out = append(out, map[string]any{"category_id": id, "amount": a})
	}
	sort.Slice(out, func(i, j int) bool { return out[i]["category_id"].(int64) < out[j]["category_id"].(int64) })
	writeJSON(w, http.StatusOK, out)
	return nil
}

// apiSetBudgets remplace tous les plafonds : une catégorie absente de la liste n'en a plus.
func (s *server) apiSetBudgets(w http.ResponseWriter, r *http.Request, c apiCtx) error {
	p, ok, err := s.apiProj(w, r, c, levelAdmin)
	if !ok || err != nil {
		return err
	}
	var in struct {
		Budgets *[]struct {
			CategoryID int64   `json:"category_id"`
			Amount     float64 `json:"amount"`
		} `json:"budgets"`
	}
	if !readJSON(w, r, &in) {
		return nil
	}
	if in.Budgets == nil { // un corps tronqué ne retire pas tous les plafonds
		apiError(w, http.StatusUnprocessableEntity, "budgets is required, an empty list removes every cap")
		return nil
	}
	rows, err := s.budgetRows(p.ID)
	if err != nil {
		return err
	}
	var ids []int64
	known := map[int64]bool{}
	for _, row := range rows {
		ids = append(ids, row.ID)
		known[row.ID] = true
	}
	caps := map[int64]float64{}
	for _, b := range *in.Budgets {
		if !known[b.CategoryID] || math.IsNaN(b.Amount) || b.Amount < 0 || b.Amount > 1e9 {
			apiError(w, http.StatusUnprocessableEntity, "each budget needs a category_id of the project and an amount of zero or more")
			return nil
		}
		caps[b.CategoryID] = math.Round(b.Amount*100) / 100
	}
	if err := s.st.SetBudgets(p.ID, ids, caps); err != nil {
		return err
	}
	return s.writeBudgets(w, p.ID)
}

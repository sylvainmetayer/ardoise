package main

import (
	"database/sql"
	"errors"
	"net/http"
	"strconv"
	"strings"
)

// API v1 : l'API propre d'Ardoise, pour son appli Android (issue #5). Lecture seule pour l'instant ;
// sa description est dans api/openapi.yaml.
//
// Le jeton voyage dans « Authorization: Bearer … » : un mot de passe d'appli (il désigne son compte)
// ou le jeton d'un lien d'invité sans mot de passe (il désigne son projet).

const apiV1 = "/api/v1"

// apiCtx : qui appelle. Un compte (uid) ou un invité (share).
type apiCtx struct {
	uid   string
	share *Share
}

func apiError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

// AppPasswordUser rend le compte d'un mot de passe d'appli. Le jeton fait 128 bits aléatoires :
// le chercher par son empreinte ne dit rien à qui mesure le temps de réponse.
func (s *Store) AppPasswordUser(token string) (string, error) {
	var uid string
	err := s.db.QueryRow(`SELECT user_id FROM app_passwords WHERE hash=?`, hashToken(token)).Scan(&uid)
	if errors.Is(err, sql.ErrNoRows) {
		return "", errNotFound
	}
	return uid, err
}

func (s *server) api(h func(w http.ResponseWriter, r *http.Request, c apiCtx) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ip, now := s.clientIP(r), s.now()
		if s.fails.blocked(ip, now) {
			apiError(w, http.StatusTooManyRequests, "too many failed logins, retry later")
			return
		}
		deny := func(msg string) {
			w.Header().Set("WWW-Authenticate", `Bearer realm="Ardoise"`)
			apiError(w, http.StatusUnauthorized, msg)
		}
		token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if token = strings.TrimSpace(token); !ok || token == "" {
			deny("authentication required")
			return
		}
		var c apiCtx
		uid, err := s.st.AppPasswordUser(token)
		switch {
		case err == nil:
			c.uid = uid
		case errors.Is(err, errNotFound):
			sh, err := s.st.LinkShare(token)
			if err != nil && !errors.Is(err, errNotFound) {
				serverError(w, err)
				return
			}
			// Un lien protégé par un mot de passe ne passe pas par ici : son jeton seul ne suffit pas.
			if err != nil || (sh.Passwd != nil && *sh.Passwd != "") {
				s.fails.fail(ip, now)
				deny("invalid token")
				return
			}
			c.share = &sh
		default:
			serverError(w, err)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		if err := h(w, r, c); err != nil {
			serverError(w, err)
		}
	}
}

// level rend le niveau d'accès de l'appelant sur un projet, 0 s'il n'en a pas.
func (s *server) apiLevel(c apiCtx, pid string) (int, error) {
	if c.share == nil {
		return s.st.AccessLevel(c.uid, pid)
	}
	if c.share.ProjectID != pid {
		return 0, nil
	}
	// Comme sur le web : un lien saisit au plus des dépenses.
	return min(c.share.AccessLevel, levelParticipant), nil
}

func (s *server) apiRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET "+apiV1+"/me", s.api(s.apiMe))
	mux.HandleFunc("GET "+apiV1+"/projects", s.api(s.apiProjects))
	mux.HandleFunc("GET "+apiV1+"/projects/{pid}/sync", s.api(s.apiSync))
}

func (s *server) apiMe(w http.ResponseWriter, _ *http.Request, c apiCtx) error {
	if c.share == nil {
		writeJSON(w, http.StatusOK, map[string]any{"kind": "account", "user": c.uid})
		return nil
	}
	actor, err := s.linkActor(*c.share)
	if err != nil {
		return err
	}
	out := map[string]any{"kind": "guest", "name": actor, "project_id": c.share.ProjectID}
	if mid, err := s.st.LinkMember(c.share.ID); err != nil {
		return err
	} else if mid != nil {
		out["member_id"] = *mid
	}
	writeJSON(w, http.StatusOK, out)
	return nil
}

func apiProject(p Project, level int) map[string]any {
	return map[string]any{"id": p.ID, "name": p.Name, "currency": p.CurrencyName, "archived_at": p.ArchivedTs,
		"deletion_disabled": p.DeletionDisabled, "access_level": level, "last_changed": p.LastChanged}
}

func (s *server) apiProjects(w http.ResponseWriter, _ *http.Request, c apiCtx) error {
	ids := []string{}
	if c.share != nil {
		ids = append(ids, c.share.ProjectID)
	} else {
		var err error
		if ids, err = s.st.ProjectIDsOf(c.uid); err != nil {
			return err
		}
	}
	out := make([]map[string]any, 0, len(ids))
	for _, id := range ids {
		level, err := s.apiLevel(c, id)
		if err != nil {
			return err
		}
		p, err := s.st.Project(id)
		if errors.Is(err, errNotFound) || level < levelViewer {
			continue
		} else if err != nil {
			return err
		}
		out = append(out, apiProject(p, level))
	}
	writeJSON(w, http.StatusOK, out)
	return nil
}

func apiLabels(ls []Label) []map[string]any {
	out := make([]map[string]any, 0, len(ls))
	for _, l := range ls {
		out = append(out, map[string]any{"id": l.ID, "name": l.Name, "icon": l.Icon, "color": l.Color, "order": l.Order})
	}
	return out
}

// apiSync rend l'état d'un projet. Personnes, catégories et moyens de paiement viennent toujours en entier ;
// les dépenses seulement si elles ont changé après ?since=, corbeille comprise (deleted). bill_ids liste toutes
// les dépenses encore connues du serveur : celles que le client a en plus ont été supprimées pour de bon.
func (s *server) apiSync(w http.ResponseWriter, r *http.Request, c apiCtx) error {
	pid := r.PathValue("pid")
	level, err := s.apiLevel(c, pid)
	if err != nil {
		return err
	}
	p, err := s.st.Project(pid)
	if level < levelViewer || errors.Is(err, errNotFound) {
		// Même réponse que le projet existe ou non : ne pas révéler les identifiants de projet.
		apiError(w, http.StatusNotFound, "project not found")
		return nil
	} else if err != nil {
		return err
	}
	f := BillFilter{}
	if v := r.URL.Query().Get("since"); v != "" {
		since, err := strconv.ParseInt(v, 10, 64)
		if err != nil || since < 0 {
			apiError(w, http.StatusBadRequest, "since must be a positive integer")
			return nil
		}
		f.Since, f.HasSince = since, true
	}
	now := s.now() // lu avant les dépenses : une modification pendant la lecture sera revue au prochain appel
	members, err := s.st.Members(pid, 0)
	if err != nil {
		return err
	}
	cats, err := s.st.Labels(pid, "categories", "m")
	if err != nil {
		return err
	}
	modes, err := s.st.Labels(pid, "payment_modes", "m")
	if err != nil {
		return err
	}
	bills, err := s.st.Bills(pid, f)
	if err != nil {
		return err
	}
	ids, err := s.st.BillIDs(pid, nil)
	if err != nil {
		return err
	}
	ms := make([]map[string]any, 0, len(members))
	for _, m := range members {
		ms = append(ms, map[string]any{"id": m.ID, "name": m.Name, "weight": m.Weight, "activated": m.Activated,
			"user_id": m.UserID, "last_changed": m.LastChanged})
	}
	bs := make([]map[string]any, 0, len(bills))
	for _, b := range bills {
		owers := b.OwerIDs
		if owers == nil {
			owers = []int64{}
		}
		bs = append(bs, map[string]any{"id": b.ID, "what": b.What, "comment": b.Comment, "amount": b.Amount,
			"timestamp": b.Timestamp, "payer_id": b.PayerID, "ower_ids": owers, "category_id": b.CategoryID,
			"payment_mode_id": b.PaymentModeID, "repeat": b.Repeat, "repeat_freq": b.RepeatFreq,
			"repeat_all_active": b.RepeatAllActive != 0, "repeat_until": b.RepeatUntil,
			"deleted": b.Deleted != 0, "last_changed": b.LastChanged})
	}
	if ids == nil {
		ids = []int64{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		// À renvoyer tel quel dans ?since= : une seconde de recouvrement, pour ne rien manquer de la seconde en cours.
		"next_since": now - 1,
		"project":    apiProject(p, level), "members": ms, "categories": apiLabels(cats), "payment_modes": apiLabels(modes),
		"reimbursement_category_id": categoryReimburse, "bills": bs, "bill_ids": ids,
	})
	return nil
}

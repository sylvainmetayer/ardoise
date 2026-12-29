package main

import (
	"database/sql"
	"errors"
	"net/http"
	"strconv"
	"strings"
)

// API v1 : l'API propre d'Ardoise, pour son appli Android (issue #5). Ici la connexion et la lecture,
// l'écriture dans api_v1_ecriture.go ; sa description est dans api/openapi.yaml.
//
// Le jeton voyage dans « Authorization: Bearer … » : un mot de passe d'appli (il désigne son compte)
// ou le jeton d'un lien d'invité sans mot de passe (il désigne son projet).

const (
	apiV1       = "/api/v1"
	syncOverlap = 300 // secondes
)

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
		w.Header().Set("Cache-Control", "no-store")
		ip, now := s.clientIP(r), s.now()
		if s.fails.blocked(ip, now) {
			apiError(w, http.StatusTooManyRequests, "too many failed logins, retry later")
			return
		}
		deny := func(msg string) {
			w.Header().Set("WWW-Authenticate", `Bearer realm="Ardoise"`)
			apiError(w, http.StatusUnauthorized, msg)
		}
		// Le nom du schéma s'écrit en toute casse (RFC 7235).
		scheme, token, _ := strings.Cut(r.Header.Get("Authorization"), " ")
		if token = strings.TrimSpace(token); !strings.EqualFold(scheme, "Bearer") || token == "" {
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
			if err != nil {
				s.fails.fail(ip, now)
				deny("invalid token")
				return
			}
			// Un lien protégé par un mot de passe ne passe pas par ici : son jeton seul ne suffit pas.
			// Le jeton est le bon, ce n'est pas un essai au hasard : il ne compte pas comme un échec.
			if sh.Passwd != nil && *sh.Passwd != "" {
				deny("this guest link has a password, it cannot be used here")
				return
			}
			c.share = &sh
		default:
			serverError(w, err)
			return
		}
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
	mux.HandleFunc("POST "+apiV1+"/projects/{pid}/bills", s.api(s.apiCreateBill))
	mux.HandleFunc("PATCH "+apiV1+"/projects/{pid}/bills/{bid}", s.api(s.apiEditBill))
	mux.HandleFunc("POST "+apiV1+"/projects/{pid}/phrase", s.api(s.apiPhrase))
	mux.HandleFunc("DELETE "+apiV1+"/projects/{pid}/bills/{bid}", s.api(s.apiDeleteBill))
	mux.HandleFunc("POST "+apiV1+"/projects/{pid}/bills/{bid}/move", s.api(s.apiMoveBill))
	mux.HandleFunc("GET "+apiV1+"/projects/{pid}/journal", s.api(s.apiJournal))
	mux.HandleFunc("GET "+apiV1+"/projects/{pid}/bills/{bid}/history", s.api(s.apiHistory))
	mux.HandleFunc("GET "+apiV1+"/projects/{pid}/bills/{bid}/attachment", s.api(s.apiGetPiece))
	mux.HandleFunc("PUT "+apiV1+"/projects/{pid}/bills/{bid}/attachment", s.api(s.apiPutPiece))
	mux.HandleFunc("DELETE "+apiV1+"/projects/{pid}/bills/{bid}/attachment", s.api(s.apiDeletePiece))
	mux.HandleFunc("POST "+apiV1+"/projects", s.api(s.apiNewProject))
	mux.HandleFunc("POST "+apiV1+"/projects/{pid}/members", s.api(s.apiSaveMember))
	mux.HandleFunc("PATCH "+apiV1+"/projects/{pid}/members/{mid}", s.api(s.apiSaveMember))
	for seg, table := range map[string]string{"categories": "categories", "payment-modes": "payment_modes"} {
		mux.HandleFunc("POST "+apiV1+"/projects/{pid}/"+seg, s.api(s.apiSaveLabel(table)))
		mux.HandleFunc("PATCH "+apiV1+"/projects/{pid}/"+seg+"/{lid}", s.api(s.apiSaveLabel(table)))
		mux.HandleFunc("DELETE "+apiV1+"/projects/{pid}/"+seg+"/{lid}", s.api(s.apiDeleteLabel(table)))
	}
	mux.HandleFunc("POST "+apiV1+"/projects/{pid}/inbox", s.api(s.apiInbox))
	mux.HandleFunc("PATCH "+apiV1+"/projects/{pid}", s.api(s.apiSaveProject))
	mux.HandleFunc("GET "+apiV1+"/projects/{pid}/shares", s.api(s.apiShares))
	mux.HandleFunc("PUT "+apiV1+"/projects/{pid}/shares", s.api(s.apiSetShare))
	mux.HandleFunc("POST "+apiV1+"/projects/{pid}/members/{mid}/claim", s.api(s.apiClaimMember))
	mux.HandleFunc("GET "+apiV1+"/projects/{pid}/notifications", s.api(s.apiNotifications))
	mux.HandleFunc("PUT "+apiV1+"/projects/{pid}/notifications", s.api(s.apiSetNotifications))
	mux.HandleFunc("DELETE "+apiV1+"/projects/{pid}/trash", s.api(s.apiEmptyTrash))
	mux.HandleFunc("DELETE "+apiV1+"/projects/{pid}/trash/{bid}", s.api(s.apiPurgeBill))
	mux.HandleFunc("GET "+apiV1+"/projects/{pid}/links", s.api(s.apiLinks))
	mux.HandleFunc("POST "+apiV1+"/projects/{pid}/links", s.api(s.apiNewLink))
	mux.HandleFunc("DELETE "+apiV1+"/projects/{pid}/links/{lid}", s.api(s.apiDeleteLink))
	mux.HandleFunc("GET "+apiV1+"/projects/{pid}/budgets", s.api(s.apiBudgets))
	mux.HandleFunc("PUT "+apiV1+"/projects/{pid}/budgets", s.api(s.apiSetBudgets))
	mux.HandleFunc("GET "+apiV1+"/auth", s.apiAuthInfo)
	mux.HandleFunc("POST "+apiV1+"/auth/oidc", s.apiAuthOIDC)
	mux.HandleFunc("POST "+apiV1+"/auth/code", s.apiAuthCode)
	mux.HandleFunc("DELETE "+apiV1+"/token", s.api(s.apiRevoke))
	// Le jeton est dans un en-tête, mais la norme MCP demande aussi de refuser une page d'un autre site.
	mux.Handle(apiV1+"/mcp", http.NewCrossOriginProtection().Handler(s.api(s.mcp)))
	// Une adresse inconnue de l'API répond en JSON, pas par la page 404 du web.
	mux.HandleFunc(apiV1+"/", func(w http.ResponseWriter, _ *http.Request) { apiError(w, http.StatusNotFound, "unknown route") })
}

func (s *server) apiMe(w http.ResponseWriter, _ *http.Request, c apiCtx) error {
	if c.share == nil {
		writeJSON(w, http.StatusOK, map[string]any{"kind": "account", "user": c.uid})
		return nil
	}
	// label : le libellé du lien, tel quel ; le nom de la personne se lit dans la synchro par member_id.
	out := map[string]any{"kind": "guest", "label": c.share.Label, "project_id": c.share.ProjectID}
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
	out, err := s.apiProjectList(c)
	if err != nil {
		return err
	}
	// my_balance : comme la page « Projets » du site, pour un compte rattaché à une personne du projet.
	for _, p := range out {
		if c.share != nil {
			break
		}
		bal, members, err := s.balances(p["id"].(string))
		if err != nil {
			return err
		}
		if mine, ok := balanceOfAccount(bal, members, c.uid); ok {
			p["my_balance"] = mine
		}
	}
	writeJSON(w, http.StatusOK, out)
	return nil
}

// apiProjectList : les projets que le jeton peut lire.
func (s *server) apiProjectList(c apiCtx) ([]map[string]any, error) {
	ids := []string{}
	if c.share != nil {
		ids = append(ids, c.share.ProjectID)
	} else {
		var err error
		if ids, err = s.st.ProjectIDsOf(c.uid); err != nil {
			return nil, err
		}
	}
	out := make([]map[string]any, 0, len(ids))
	for _, id := range ids {
		level, err := s.apiLevel(c, id)
		if err != nil {
			return nil, err
		}
		p, err := s.st.Project(id)
		if errors.Is(err, errNotFound) || level < levelViewer {
			continue
		} else if err != nil {
			return nil, err
		}
		out = append(out, apiProject(p, level))
	}
	return out, nil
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
// les dépenses encore connues du serveur, corbeille comprise : celles que le client a en plus ont été supprimées
// pour de bon. Les lectures ne sont pas faites d'un seul trait : une dépense peut citer une personne arrivée
// juste après, le client la retrouve à l'appel suivant.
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
			apiError(w, http.StatusBadRequest, "since must be a non-negative integer")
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
		ms = append(ms, apiMember(m, c.share != nil))
	}
	attached, err := s.st.AttachedBills(pid)
	if err != nil {
		return err
	}
	bs := make([]map[string]any, 0, len(bills))
	for _, b := range bills {
		bs = append(bs, apiBill(b, attached[b.ID]))
	}
	if ids == nil {
		ids = []int64{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		// À renvoyer tel quel dans ?since=. Une dépense est datée au début de sa requête et écrite à la fin :
		// le recouvrement couvre la plus longue (envoi d'une pièce jointe, 2 min). Le client reçoit donc
		// des dépenses qu'il a déjà, et les remplace.
		"next_since": now - syncOverlap,
		"project":    apiProject(p, level), "members": ms, "categories": apiLabels(cats), "payment_modes": apiLabels(modes),
		"reimbursement_category_id": categoryReimburse, "bills": bs, "bill_ids": ids,
	})
	return nil
}

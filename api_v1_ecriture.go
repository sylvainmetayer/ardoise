package main

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log"
	"math"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// API v1, écriture : créer, modifier, mettre à la corbeille une dépense, et sa pièce jointe.
// Un remboursement est une dépense de catégorie reimbursement_category_id.

const (
	apiBodyMax   = 64 << 10  // un corps JSON de dépense
	minTimestamp = 946684800 // 1er janvier 2000
)

// apiBillInput : ce que l'appli envoie. Les pointeurs distinguent « absent » de « vide » pour la modification.
type apiBillInput struct {
	What            *string  `json:"what"`
	Comment         *string  `json:"comment"`
	Amount          *float64 `json:"amount"`
	Timestamp       *int64   `json:"timestamp"`
	PayerID         *int64   `json:"payer_id"`
	OwerIDs         []int64  `json:"ower_ids"`
	CategoryID      *int64   `json:"category_id"`
	PaymentModeID   *int64   `json:"payment_mode_id"`
	Repeat          *string  `json:"repeat"`
	RepeatFreq      *int64   `json:"repeat_freq"`
	RepeatAllActive *bool    `json:"repeat_all_active"`
	RepeatUntil     *string  `json:"repeat_until"`
	RepeatSkip      *string  `json:"repeat_skip"`
	Deleted         *bool    `json:"deleted"`
	// Champs de lecture : l'appli peut renvoyer une dépense reçue de la synchro, ils sont ignorés.
	ID            any `json:"id"`
	HasAttachment any `json:"has_attachment"`
	LastChanged   any `json:"last_changed"`
	TicketTotal   any `json:"ticket_total"`
}

func apiBill(b Bill, attached bool) map[string]any {
	owers := b.OwerIDs
	if owers == nil {
		owers = []int64{}
	}
	m := map[string]any{"id": b.ID, "what": b.What, "comment": b.Comment, "amount": b.Amount,
		"timestamp": b.Timestamp, "payer_id": b.PayerID, "ower_ids": owers, "category_id": b.CategoryID,
		"payment_mode_id": b.PaymentModeID, "repeat": b.Repeat, "repeat_freq": b.RepeatFreq,
		"repeat_all_active": b.RepeatAllActive != 0, "repeat_until": b.RepeatUntil,
		"deleted": b.Deleted != 0, "has_attachment": attached, "last_changed": b.LastChanged}
	if b.RepeatSkip != "" {
		m["repeat_skip"] = b.RepeatSkip
	}
	if b.RepeatResume != "" {
		m["repeat_resume"] = b.RepeatResume
	}
	if b.RepeatDay > 0 {
		m["repeat_day"] = b.RepeatDay
	}
	if b.TicketTotal > 0 {
		m["ticket_total"] = b.TicketTotal // absent d'une dépense seule : l'ancienne appli ne le lit pas
	}
	return m
}

// apiProj ouvre un projet pour qui a au moins le niveau demandé. Faux : la réponse est déjà écrite.
func (s *server) apiProj(w http.ResponseWriter, r *http.Request, c apiCtx, need int) (Project, bool, error) {
	pid := r.PathValue("pid")
	level, err := s.apiLevel(c, pid)
	if err != nil {
		return Project{}, false, err
	}
	p, err := s.st.Project(pid)
	if level < levelViewer || errors.Is(err, errNotFound) {
		// Même réponse que le projet existe ou non : ne pas révéler les identifiants de projet.
		apiError(w, http.StatusNotFound, "project not found")
		return Project{}, false, nil
	} else if err != nil {
		return Project{}, false, err
	}
	if level < need {
		apiError(w, http.StatusForbidden, "this token may only read this project")
		return Project{}, false, nil
	}
	return p, true, nil
}

// apiPctx : l'appelant tel que le journal et ntfy le nomment.
func (s *server) apiPctx(c apiCtx, pid string) (pctx, error) {
	if c.share == nil {
		return pctx{uid: c.uid, pid: pid}, nil
	}
	actor, err := s.linkActor(*c.share)
	return pctx{pid: pid, actor: actor}, err
}

// apiApplyBill reporte la demande sur la dépense et la vérifie. Rend les bénéficiaires à enregistrer
// (nil : inchangés) ou le message d'erreur.
func (s *server) apiApplyBill(b *Bill, in apiBillInput, create bool) ([]int64, string, error) {
	members, _, err := s.memberIndex(b.ProjectID)
	if err != nil {
		return nil, "", err
	}
	// Comme le formulaire du web : une personne sortie du partage ne reçoit pas de nouvelle dépense,
	// mais reste sur celles où elle figure déjà.
	was := map[int64]bool{b.PayerID: !create}
	for _, id := range b.OwerIDs {
		was[id] = !create
	}
	person := func(id int64) bool { m, ok := members[id]; return ok && (m.Activated || was[id]) }
	// Une dépense déjà enregistrée (import de Cospend, MoneyBuster) peut porter des valeurs que cette API
	// refuserait : seuls les champs envoyés sont vérifiés, pour qu'elle reste modifiable.
	if in.What != nil || create {
		if in.What != nil {
			b.What = strings.TrimSpace(*in.What)
		}
		if b.What == "" || utf8.RuneCountInString(b.What) > 300 {
			return nil, "what must have 1 to 300 characters", nil
		}
	}
	if in.Comment != nil {
		if b.Comment = strings.TrimSpace(*in.Comment); utf8.RuneCountInString(b.Comment) > 1000 {
			return nil, "comment must have at most 1000 characters", nil
		}
	}
	if in.Amount != nil || create {
		if in.Amount == nil || math.IsNaN(*in.Amount) || math.IsInf(*in.Amount, 0) || *in.Amount <= 0 || *in.Amount > 1e9 {
			return nil, "amount must be greater than zero", nil
		}
		if b.Amount = math.Round(*in.Amount*100) / 100; b.Amount <= 0 {
			return nil, "amount must be at least one cent", nil
		}
	}
	if in.Timestamp != nil || create {
		// Bornes larges : une date absurde avec une répétition ferait créer des milliers de dépenses.
		if in.Timestamp == nil || *in.Timestamp < minTimestamp || *in.Timestamp > s.now()+10*365*24*3600 {
			return nil, "timestamp must be a date between 2000 and ten years from now", nil
		}
		b.Timestamp = *in.Timestamp
	}
	if in.PayerID != nil || create {
		if in.PayerID == nil || !person(*in.PayerID) {
			return nil, "payer_id is not an active person of this project", nil
		}
		b.PayerID = *in.PayerID
	}
	var owers []int64
	if in.OwerIDs != nil || create {
		seen := map[int64]bool{}
		for _, id := range in.OwerIDs {
			if !person(id) {
				return nil, "ower_ids holds someone who is not an active person of this project", nil
			}
			if !seen[id] {
				seen[id] = true
				owers = append(owers, id)
			}
		}
		if len(owers) == 0 {
			return nil, "ower_ids must name at least one person", nil
		}
	}
	if in.Repeat != nil {
		if b.Repeat = *in.Repeat; len(b.Repeat) != 1 || !strings.Contains(frequencies, b.Repeat) {
			return nil, "repeat must be one of n, d, w, b, s, m, y", nil
		}
	}
	if in.RepeatFreq != nil {
		if b.RepeatFreq = *in.RepeatFreq; b.RepeatFreq < 1 || b.RepeatFreq > 1000 {
			return nil, "repeat_freq must be between 1 and 1000", nil
		}
	}
	if in.RepeatAllActive != nil {
		b.RepeatAllActive = 0
		if *in.RepeatAllActive {
			b.RepeatAllActive = 1
		}
	}
	if in.RepeatSkip != nil {
		if !validSkip(*in.RepeatSkip) {
			return nil, "repeat_skip must be a date (YYYY-MM-DD, 2100 at most) or empty", nil
		}
		b.RepeatSkip = *in.RepeatSkip
	}
	if in.RepeatUntil != nil {
		b.RepeatUntil = in.RepeatUntil
		if *in.RepeatUntil == "" {
			b.RepeatUntil = nil
		} else if _, err := time.Parse("2006-01-02", *in.RepeatUntil); err != nil {
			return nil, "repeat_until must be a date (YYYY-MM-DD)", nil
		}
	}
	// Un saut qui ne sautera rien n'est pas gardé en silence : la répétition est passée à une dépense plus récente
	// pendant que l'appli était hors ligne, ou la date est déjà derrière.
	if in.RepeatSkip != nil && *in.RepeatSkip != "" {
		bare := *b
		bare.RepeatSkip = ""
		if next, ok := nextRepeat(bare); !ok || *in.RepeatSkip < next.Format("2006-01-02") {
			return nil, "repeat_skip must be an upcoming date of an expense that still repeats", nil
		}
	}
	if in.Deleted != nil && !create {
		b.Deleted = 0
		if *in.Deleted {
			b.Deleted = 1
		}
	}
	if in.CategoryID != nil {
		if b.CategoryID = *in.CategoryID; b.CategoryID != 0 && b.CategoryID != categoryReimburse {
			if ok, err := s.hasLabel(b.ProjectID, "categories", b.CategoryID, nil); err != nil || !ok {
				return nil, "category_id is not a category of this project", err
			}
		}
	}
	if in.PaymentModeID != nil {
		// La lettre des anciens clients de Cospend suit l'identifiant, comme dans l'API Cospend.
		b.PaymentModeID, b.PaymentMode = *in.PaymentModeID, "n"
		if b.PaymentModeID != 0 {
			if ok, err := s.hasLabel(b.ProjectID, "payment_modes", b.PaymentModeID, &b.PaymentMode); err != nil || !ok {
				return nil, "payment_mode_id is not a payment method of this project", err
			}
		}
	}
	return owers, "", nil
}

// hasLabel dit si la ligne est dans la liste du projet ; old reçoit la lettre Cospend du moyen de paiement.
func (s *server) hasLabel(pid, table string, id int64, old *string) (bool, error) {
	labels, err := s.st.Labels(pid, table, "m")
	if err != nil {
		return false, err
	}
	for _, l := range labels {
		if l.ID == id {
			if old != nil && l.OldID != nil && *l.OldID != "" {
				*old = *l.OldID
			}
			return true, nil
		}
	}
	return false, nil
}

func readBillInput(w http.ResponseWriter, r *http.Request) (apiBillInput, bool) {
	var in apiBillInput
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, apiBodyMax))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		var big *http.MaxBytesError
		if errors.As(err, &big) {
			apiError(w, http.StatusRequestEntityTooLarge, "the body is too large")
		} else {
			apiError(w, http.StatusBadRequest, "the body must be a JSON object describing an expense")
		}
		return in, false
	}
	return in, true
}

// validAPIKey : la clé anti-doublon choisie par l'appli (un UUID convient).
func validAPIKey(k string) bool {
	if len(k) < 16 || len(k) > 64 {
		return false
	}
	for _, r := range k {
		if !(r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r == '-' || r == '_') {
			return false
		}
	}
	return true
}

// apiReplay rend la dépense déjà créée avec cette clé. Faux : la clé est libre.
func (s *server) apiReplay(w http.ResponseWriter, pid, idem string) (bool, error) {
	id, err := s.st.IdemBill(idem)
	if err != nil || id == 0 {
		return false, err
	}
	old, err := s.st.Bill(pid, id)
	if errors.Is(err, errNotFound) {
		apiError(w, http.StatusConflict, "the expense created with this Idempotency-Key was deleted since")
		return true, nil
	} else if err != nil {
		return false, err
	}
	att, err := s.st.Attachment(pid, id)
	if err != nil {
		return false, err
	}
	writeJSON(w, http.StatusOK, apiBill(old, att != nil))
	return true, nil
}

func (s *server) apiCreateBill(w http.ResponseWriter, r *http.Request, c apiCtx) error {
	p, ok, err := s.apiProj(w, r, c, levelParticipant)
	if !ok || err != nil {
		return err
	}
	// Clé anti-doublon : une demande rejouée (réponse perdue, file hors ligne) rend la dépense déjà créée,
	// avant toute vérification : le projet a pu changer depuis le premier envoi. La clé désigne la demande,
	// le corps d'un rejeu n'est pas relu.
	idem := ""
	if k := r.Header.Get("Idempotency-Key"); k != "" {
		if !validAPIKey(k) {
			apiError(w, http.StatusBadRequest, "Idempotency-Key must have 16 to 64 letters, digits, - or _")
			return nil
		}
		who := c.uid
		if c.share != nil {
			who = "\x00lien" + strconv.FormatInt(c.share.ID, 10)
		}
		sum := sha256.Sum256([]byte("api\x00" + p.ID + "\x00" + who + "\x00" + k))
		idem = hex.EncodeToString(sum[:])[:40]
		if done, err := s.apiReplay(w, p.ID, idem); done || err != nil {
			return err
		}
	}
	if c.share != nil {
		if full, err := s.guestFull(p.ID); err != nil {
			return err
		} else if full {
			apiError(w, http.StatusForbidden, "this project has too many expenses for a guest link")
			return nil
		}
	}
	in, ok := readBillInput(w, r)
	if !ok {
		return nil
	}
	b := Bill{ProjectID: p.ID, PaymentMode: "n", Repeat: "n", RepeatFreq: 1}
	owers, msg, err := s.apiApplyBill(&b, in, true)
	if err != nil {
		return err
	}
	if msg != "" {
		apiError(w, http.StatusUnprocessableEntity, msg)
		return nil
	}
	// Total du ticket dont cette dépense est une part : un en-tête, car un serveur plus ancien refuse un champ inconnu du corps.
	// Ce n'est qu'un indice pour l'avis de doublon : illisible ou dépassé par le montant (part modifiée avant l'envoi), il est ignoré.
	if t, err := strconv.ParseFloat(r.Header.Get("Ticket-Total"), 64); err == nil && t >= b.Amount && t <= 1e9 {
		b.TicketTotal = math.Round(t*100) / 100
	}
	b.LastChanged = s.now()
	if idem == "" {
		err = s.st.SaveBill(&b, owers)
	} else {
		var fresh bool
		if fresh, err = s.st.SaveBillsOnce([]*Bill{&b}, [][]int64{owers}, idem, nil); err == nil && !fresh {
			// Deux envois de la même demande en même temps : l'autre a gagné.
			_, err = s.apiReplay(w, p.ID, idem)
			return err
		}
	}
	if err != nil {
		return err
	}
	b.OwerIDs = owers
	action := "add"
	if b.CategoryID == categoryReimburse {
		action = "settle"
	}
	if err := s.apiRecord(c, &p, action, b); err != nil {
		return err
	}
	writeJSON(w, http.StatusCreated, apiBill(b, false))
	return nil
}

// claim réserve la clé anti-doublon dans la transaction qui écrit la dépense, et purge les plus anciennes : un arrêt du
// serveur ne laisse jamais une clé sans dépense, qui ferait passer une saisie perdue pour déjà faite. Faux : elle a déjà servi.
func claim(tx *sql.Tx, key, projectID string, now int64) (bool, error) {
	if _, err := tx.Exec(`DELETE FROM idempotency WHERE ts < ?`, now-idempotencyKeep); err != nil {
		return false, err
	}
	res, err := tx.Exec(`INSERT OR IGNORE INTO idempotency(key, project_id, ts) VALUES(?,?,?)`, key, projectID, now)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// SaveBillsOnce crée les dépenses d'une saisie et leur lie la clé anti-doublon dans la même transaction : jamais de clé sans
// dépense, ni l'inverse. pieces : la pièce de chaque dépense, fichiers déjà écrits, ou nil ; dans la même transaction elle
// aussi, sinon un arrêt juste après la dépense la perdrait sans que le renvoi le voie. Faux : la clé a déjà servi, rien n'est écrit.
func (s *Store) SaveBillsOnce(bills []*Bill, owers [][]int64, key string, pieces []*Attachment) (bool, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	if fresh, err := claim(tx, key, bills[0].ProjectID, bills[0].LastChanged); err != nil || !fresh {
		return false, err
	}
	for i, b := range bills {
		if err := saveBill(tx, b, owers[i]); err != nil {
			return false, err
		}
		if pieces != nil {
			pieces[i].BillID = b.ID
			if _, err := setAttachment(tx, pieces[i]); err != nil {
				return false, err
			}
		}
	}
	if _, err := tx.Exec(`UPDATE idempotency SET bill_id=? WHERE key=?`, bills[0].ID, key); err != nil {
		return false, err
	}
	return true, tx.Commit()
}

// SaveBillsEach crée en une transaction les dépenses dont la clé n'a jamais servi, et rend celles-là : keys[i] est la clé de
// bills[i]. Toutes ont les mêmes personnes.
func (s *Store) SaveBillsEach(bills []*Bill, owers []int64, keys []string) ([]*Bill, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var fresh []*Bill
	for i, b := range bills {
		if ok, err := claim(tx, keys[i], b.ProjectID, b.LastChanged); err != nil {
			return nil, err
		} else if !ok {
			continue
		}
		if err := saveBill(tx, b, owers); err != nil {
			return nil, err
		}
		fresh = append(fresh, b)
	}
	return fresh, tx.Commit()
}

// apiRecord écrit le journal et prévient ntfy ; le plafond n'est regardé que pour une dépense hors corbeille.
func (s *server) apiRecord(c apiCtx, p *Project, action string, b Bill) error {
	pc, err := s.apiPctx(c, p.ID)
	if err != nil {
		return err
	}
	who := pc.uid
	if who == "" {
		who = pc.actor
	}
	s.record(p, who, action, billLine(b), b.ID, actions[action][1] != "" && !(action == "edit" && s.quietEdit(p.ID, who)))
	if (action == "add" || action == "edit") && b.Deleted == 0 {
		s.checkBudget(p, b)
	}
	return nil
}

// quietEdit dit si cette personne a déjà fait notifier une modification dans ce projet depuis moins d'une minute :
// l'appli envoie une modification en masse dépense par dépense, une seule notification suffit.
func (s *server) quietEdit(pid, who string) bool {
	key, now := pid+"\x00"+who, s.now()
	s.lastEditMu.Lock()
	defer s.lastEditMu.Unlock()
	if last, ok := s.lastEdit[key]; ok && now-last < 60 {
		return true
	}
	if s.lastEdit == nil {
		s.lastEdit = map[string]int64{}
	}
	s.lastEdit[key] = now
	return false
}

// apiEditBill : pour un même champ, le dernier enregistrement gagne. Seuls les champs envoyés changent ; deleted:false sort de la corbeille.
func (s *server) apiEditBill(w http.ResponseWriter, r *http.Request, c apiCtx) error {
	p, ok, err := s.apiProj(w, r, c, levelParticipant)
	if !ok || err != nil {
		return err
	}
	in, ok := readBillInput(w, r)
	if !ok {
		return nil
	}
	defer s.lockBills(r)()
	b, err := s.st.Bill(p.ID, pathID(r, "bid"))
	if errors.Is(err, errNotFound) {
		apiError(w, http.StatusNotFound, "expense not found")
		return nil
	} else if err != nil {
		return err
	}
	wasDeleted, wasRepeat, wasFreq := b.Deleted != 0, b.Repeat, b.RepeatFreq
	owers, msg, err := s.apiApplyBill(&b, in, false)
	if err != nil {
		return err
	}
	if msg != "" {
		apiError(w, http.StatusUnprocessableEntity, msg)
		return nil
	}
	// L'appli n'avait pas encore reçu que le passage horaire a donné la répétition à la dépense suivante : la remettre
	// ferait tourner deux séries. « n » passe : l'appli l'envoie aussi pour effacer une vieille date de fin.
	if in.Repeat != nil && wasRepeat == "n" && b.Repeat != "n" {
		handed, err := s.st.RepeatHanded(p.ID, b.ID)
		if err != nil {
			return err
		}
		if b.Repeat == handed && b.RepeatFreq == wasFreq {
			apiError(w, http.StatusUnprocessableEntity, "a later expense carries the repetition now")
			return nil
		}
	}
	if p.DeletionDisabled && b.Deleted != 0 && !wasDeleted {
		apiError(w, http.StatusForbidden, "this project does not allow deleting expenses")
		return nil
	}
	b.LastChanged = s.now()
	if err := s.st.SaveBill(&b, owers); err != nil {
		return err
	}
	if b, err = s.st.Bill(p.ID, b.ID); errors.Is(err, errNotFound) {
		// Supprimée pour de bon depuis le web pendant la demande : rien n'a été écrit.
		apiError(w, http.StatusNotFound, "expense not found")
		return nil
	} else if err != nil {
		return err
	}
	action := "edit"
	if b.Deleted != 0 && !wasDeleted {
		action = "trash"
	} else if b.Deleted == 0 && wasDeleted {
		action = "restore"
	}
	if err := s.apiRecord(c, &p, action, b); err != nil {
		return err
	}
	att, err := s.st.Attachment(p.ID, b.ID)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, apiBill(b, att != nil))
	return nil
}

// apiDeleteBill met la dépense à la corbeille ; la supprimer pour de bon reste une action du web.
func (s *server) apiDeleteBill(w http.ResponseWriter, r *http.Request, c apiCtx) error {
	p, ok, err := s.apiProj(w, r, c, levelParticipant)
	if !ok || err != nil {
		return err
	}
	if p.DeletionDisabled {
		apiError(w, http.StatusForbidden, "this project does not allow deleting expenses")
		return nil
	}
	defer s.lockBills(r)()
	b, err := s.st.Bill(p.ID, pathID(r, "bid"))
	if errors.Is(err, errNotFound) {
		apiError(w, http.StatusNotFound, "expense not found")
		return nil
	} else if err != nil {
		return err
	}
	if b.Deleted == 0 {
		b.Deleted, b.LastChanged = 1, s.now()
		if err := s.st.SaveBill(&b, nil); err != nil {
			return err
		}
		if err := s.apiRecord(c, &p, "trash", b); err != nil {
			return err
		}
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// apiMoveBill déplace une dépense vers un autre projet du compte. Comptes seulement, comme sur le web (pas de route /i/).
func (s *server) apiMoveBill(w http.ResponseWriter, r *http.Request, c apiCtx) error {
	if c.share != nil {
		apiError(w, http.StatusForbidden, "a guest link cannot move an expense")
		return nil
	}
	var in struct {
		To string `json:"to"`
	}
	if !readJSON(w, r, &in) {
		return nil
	}
	defer s.lockBills(r)()
	p, b, ok, err := s.apiLiveBill(w, r, c, levelParticipant)
	if !ok || err != nil {
		return err
	}
	if p.DeletionDisabled { // le déplacement retire la dépense d'ici pour de bon
		apiError(w, http.StatusForbidden, "this project does not allow deleting expenses")
		return nil
	}
	members, err := s.st.Members(p.ID, 0)
	if err != nil {
		return err
	}
	m, err := s.moveBill(c.uid, c.uid, &p, members, b, in.To)
	if err != nil {
		return err
	}
	switch {
	case len(m.missing) > 0:
		writeJSON(w, m.status, map[string]any{"error": "people are missing from the destination project", "missing": m.missing})
	case m.status == http.StatusForbidden:
		apiError(w, m.status, "this token may only read the destination project")
	case m.status != 0:
		// Jamais 404 : l'appli le lit comme « la dépense n'existe plus » ou « serveur trop ancien ».
		apiError(w, http.StatusUnprocessableEntity, "choose another project, not archived")
	default:
		att, err := s.st.Attachment(m.dest.ID, m.bill.ID)
		if err != nil {
			return err
		}
		writeJSON(w, http.StatusOK, map[string]any{"project_id": m.dest.ID, "bill": apiBill(m.bill, att != nil)})
	}
	return nil
}

// apiLiveBill rend une dépense hors corbeille du projet, pour sa pièce jointe.
func (s *server) apiLiveBill(w http.ResponseWriter, r *http.Request, c apiCtx, need int) (Project, Bill, bool, error) {
	p, ok, err := s.apiProj(w, r, c, need)
	if !ok || err != nil {
		return p, Bill{}, false, err
	}
	b, err := s.st.Bill(p.ID, pathID(r, "bid"))
	if errors.Is(err, errNotFound) || (err == nil && b.Deleted != 0) {
		apiError(w, http.StatusNotFound, "expense not found")
		return p, b, false, nil
	}
	return p, b, err == nil, err
}

// apiHistory : les lignes du journal de la dépense, avec les phrases du site dans la langue demandée.
func (s *server) apiHistory(w http.ResponseWriter, r *http.Request, c apiCtx) error {
	p, b, ok, err := s.apiLiveBill(w, r, c, levelViewer)
	if !ok || err != nil {
		return err
	}
	entries, err := s.st.BillJournal(p.ID, b.ID)
	if err != nil {
		return err
	}
	return s.writeJournal(w, r, c, map[string]any{"complete": bornIn(entries)}, entries)
}

// apiJournal : les 200 dernières actions du projet, la plus récente d'abord, comme la page « Journal » (invités compris).
func (s *server) apiJournal(w http.ResponseWriter, r *http.Request, c apiCtx) error {
	p, ok, err := s.apiProj(w, r, c, levelViewer)
	if !ok || err != nil {
		return err
	}
	entries, err := s.st.Journal(p.ID, journalShown)
	if err != nil {
		return err
	}
	return s.writeJournal(w, r, c, map[string]any{}, entries)
}

// writeJournal ajoute à out les lignes du journal, avec les phrases du site dans la langue demandée, et répond.
func (s *server) writeJournal(w http.ResponseWriter, r *http.Request, c apiCtx, out map[string]any, entries []JournalEntry) error {
	pg, rows := page{Lang: langOf(r), Guest: c.share != nil}, make([]map[string]any, 0, len(entries))
	var members []Member
	if pg.Guest {
		var err error
		if members, err = s.st.Members(c.share.ProjectID, 0); err != nil {
			return err
		}
	}
	for _, e := range entries {
		rows = append(rows, map[string]any{"timestamp": e.Ts, "actor": pg.journalActor(e.Actor, members), "did": pg.T(actions[e.Action][0]), "what": e.What})
	}
	out["entries"] = rows
	w.Header().Set("Vary", "Accept-Language")
	writeJSON(w, http.StatusOK, out)
	return nil
}

func (s *server) apiGetPiece(w http.ResponseWriter, r *http.Request, c apiCtx) error {
	p, b, ok, err := s.apiLiveBill(w, r, c, levelViewer)
	if !ok || err != nil {
		return err
	}
	a, err := s.st.Attachment(p.ID, b.ID)
	if err != nil {
		return err
	}
	if a == nil || s.st.piecesDir == "" || a.File != filepath.Base(a.File) {
		apiError(w, http.StatusNotFound, "this expense has no attachment")
		return nil
	}
	f, err := os.Open(filepath.Join(s.st.piecesDir, a.File))
	if err != nil {
		log.Printf("pièce de la dépense %d de %s : %v", b.ID, p.ID, err) // ligne sans fichier : dossier non restauré ?
		apiError(w, http.StatusNotFound, "the file of this attachment is missing on the server")
		return nil
	}
	defer f.Close()
	disp := mime.FormatMediaType("attachment", map[string]string{"filename": a.Name})
	if disp == "" {
		disp = "attachment"
	}
	h := w.Header()
	h.Set("Content-Type", a.Mime)
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Disposition", disp)
	h.Set("Content-Security-Policy", "default-src 'none'; sandbox") // comme le web : un fichier envoyé n'exécute rien
	http.ServeContent(w, r, "", time.Time{}, f)
	return nil
}

// apiPutPiece reçoit le fichier tel quel dans le corps ; son nom d'origine vient de ?name=.
func (s *server) apiPutPiece(w http.ResponseWriter, r *http.Request, c apiCtx) error {
	p, b, ok, err := s.apiLiveBill(w, r, c, levelParticipant)
	if !ok || err != nil {
		return err
	}
	if s.demo { // avant de lire le corps
		apiError(w, http.StatusForbidden, "attachments are turned off on this demonstration server")
		return nil
	}
	if c.share != nil || p.DeletionDisabled {
		// Remplacer détruit l'ancienne pièce : interdit comme la suppression définitive d'une dépense.
		if cur, err := s.st.Attachment(p.ID, b.ID); err != nil {
			return err
		} else if cur != nil {
			apiError(w, http.StatusForbidden, "replacing an attachment is not allowed here")
			return nil
		}
	}
	release, ok := uploadSlot(w, r)
	if !ok {
		return nil
	}
	defer release()
	tooBig := func() error {
		apiError(w, http.StatusRequestEntityTooLarge, "the file is larger than 10 MB")
		return nil
	}
	if r.ContentLength > pieceMax {
		return tooBig()
	}
	var buf bytes.Buffer
	buf.Grow(int(min(max(r.ContentLength, 0), pieceMax)) + bytes.MinRead)
	if _, err := buf.ReadFrom(io.LimitReader(r.Body, pieceMax+1)); err != nil {
		apiError(w, http.StatusBadRequest, "the file could not be read")
		return nil
	}
	data := buf.Bytes()
	if len(data) > pieceMax {
		return tooBig()
	}
	if len(data) == 0 {
		apiError(w, http.StatusBadRequest, "the body is empty")
		return nil
	}
	status, _, err := s.savePiece(p.ID, b.ID, data, r.URL.Query().Get("name"))
	if err != nil {
		return err
	}
	switch status {
	case 0:
	case http.StatusUnsupportedMediaType:
		apiError(w, status, "only JPEG, PNG, WebP, HEIC and PDF files are accepted")
		return nil
	case http.StatusRequestEntityTooLarge:
		apiError(w, status, "this project has used all the room allowed for its attachments (500 MB)")
		return nil
	default:
		apiError(w, status, "expense not found")
		return nil
	}
	if err := s.apiRecord(c, &p, "attach", b); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *server) apiDeletePiece(w http.ResponseWriter, r *http.Request, c apiCtx) error {
	p, b, ok, err := s.apiLiveBill(w, r, c, levelParticipant)
	if !ok || err != nil {
		return err
	}
	if c.share != nil || p.DeletionDisabled {
		apiError(w, http.StatusForbidden, "removing an attachment is not allowed here")
		return nil
	}
	old, err := s.st.DropAttachment(p.ID, b.ID)
	if err != nil {
		return err
	}
	if old != "" {
		s.st.removePieces([]string{old})
		s.st.TouchBill(p.ID, b.ID, s.now())
		if err := s.apiRecord(c, &p, "detach", b); err != nil {
			return err
		}
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

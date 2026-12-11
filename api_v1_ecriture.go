package main

import (
	"bytes"
	"crypto/sha256"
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

const apiBodyMax = 64 << 10 // un corps JSON de dépense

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
	Deleted         *bool    `json:"deleted"`
}

func apiBill(b Bill, attached bool) map[string]any {
	owers := b.OwerIDs
	if owers == nil {
		owers = []int64{}
	}
	return map[string]any{"id": b.ID, "what": b.What, "comment": b.Comment, "amount": b.Amount,
		"timestamp": b.Timestamp, "payer_id": b.PayerID, "ower_ids": owers, "category_id": b.CategoryID,
		"payment_mode_id": b.PaymentModeID, "repeat": b.Repeat, "repeat_freq": b.RepeatFreq,
		"repeat_all_active": b.RepeatAllActive != 0, "repeat_until": b.RepeatUntil,
		"deleted": b.Deleted != 0, "has_attachment": attached, "last_changed": b.LastChanged}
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
	if in.What != nil {
		b.What = strings.TrimSpace(*in.What)
	}
	if in.Comment != nil {
		b.Comment = strings.TrimSpace(*in.Comment)
	}
	if in.Amount != nil {
		b.Amount = math.Round(*in.Amount*100) / 100
	}
	if in.Timestamp != nil {
		b.Timestamp = *in.Timestamp
	}
	if in.PayerID != nil {
		b.PayerID = *in.PayerID
	}
	if in.CategoryID != nil {
		b.CategoryID = *in.CategoryID
	}
	if in.Repeat != nil {
		b.Repeat = *in.Repeat
	}
	if in.RepeatFreq != nil {
		b.RepeatFreq = *in.RepeatFreq
	}
	if in.RepeatAllActive != nil {
		b.RepeatAllActive = 0
		if *in.RepeatAllActive {
			b.RepeatAllActive = 1
		}
	}
	if in.RepeatUntil != nil {
		if b.RepeatUntil = in.RepeatUntil; *in.RepeatUntil == "" {
			b.RepeatUntil = nil
		}
	}
	if in.Deleted != nil && !create {
		b.Deleted = 0
		if *in.Deleted {
			b.Deleted = 1
		}
	}
	switch {
	case b.What == "" || utf8.RuneCountInString(b.What) > 300:
		return nil, "what must have 1 to 300 characters", nil
	case utf8.RuneCountInString(b.Comment) > 1000:
		return nil, "comment must have at most 1000 characters", nil
	case in.Amount != nil && (math.IsNaN(*in.Amount) || math.IsInf(*in.Amount, 0)), b.Amount <= 0 || b.Amount > 1e9:
		return nil, "amount must be greater than zero", nil
	case b.Timestamp <= 0:
		return nil, "timestamp is required", nil
	case len(b.Repeat) != 1 || !strings.Contains(frequencies, b.Repeat):
		return nil, "repeat must be one of n, d, w, b, s, m, y", nil
	case b.RepeatFreq < 1 || b.RepeatFreq > 1000:
		return nil, "repeat_freq must be between 1 and 1000", nil
	}
	if b.RepeatUntil != nil {
		if _, err := time.Parse("2006-01-02", *b.RepeatUntil); err != nil {
			return nil, "repeat_until must be a date (YYYY-MM-DD)", nil
		}
	}
	if _, ok := members[b.PayerID]; !ok {
		return nil, "payer_id is not a person of this project", nil
	}
	var owers []int64
	if in.OwerIDs != nil || create {
		seen := map[int64]bool{}
		for _, id := range in.OwerIDs {
			if _, ok := members[id]; !ok {
				return nil, "ower_ids holds someone who is not a person of this project", nil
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
	if in.CategoryID != nil && b.CategoryID != 0 && b.CategoryID != categoryReimburse {
		if ok, err := s.hasLabel(b.ProjectID, "categories", b.CategoryID, nil); err != nil || !ok {
			return nil, "category_id is not a category of this project", err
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
		apiError(w, http.StatusBadRequest, "the body must be a JSON object describing an expense")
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

func (s *server) apiCreateBill(w http.ResponseWriter, r *http.Request, c apiCtx) error {
	p, ok, err := s.apiProj(w, r, c, levelParticipant)
	if !ok || err != nil {
		return err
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
	now := s.now()
	// Clé anti-doublon : une demande rejouée (réponse perdue, file hors ligne) rend la dépense déjà créée.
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
		fresh, err := s.st.IdemClaim(idem, p.ID, now)
		if err != nil {
			return err
		}
		if !fresh {
			id, err := s.st.IdemBill(idem)
			if err != nil {
				return err
			}
			old, err := s.st.Bill(p.ID, id)
			if id == 0 || errors.Is(err, errNotFound) {
				// Première demande encore en cours, ou dépense supprimée pour de bon depuis : rien à rendre.
				apiError(w, http.StatusConflict, "this Idempotency-Key is already in use, retry later or use a new one")
				return nil
			} else if err != nil {
				return err
			}
			att, err := s.st.Attachment(p.ID, id)
			if err != nil {
				return err
			}
			writeJSON(w, http.StatusOK, apiBill(old, att != nil))
			return nil
		}
	}
	b.LastChanged = now
	if err := s.st.SaveBill(&b, owers); err != nil {
		if idem != "" {
			s.st.IdemRelease(idem) // rien n'a été écrit : l'appli pourra réessayer
		}
		return err
	}
	if idem != "" {
		// shortcut: un arrêt du serveur entre les deux écritures laisse la clé sans dépense (409 au rejeu) ;
		// à mettre dans la même transaction si cela arrive un jour.
		if err := s.st.IdemSetBill(idem, b.ID); err != nil {
			return err
		}
	}
	b.OwerIDs = owers
	pc, err := s.apiPctx(c, p.ID)
	if err != nil {
		return err
	}
	action := "add"
	if b.CategoryID == categoryReimburse {
		action = "settle"
	}
	s.recordAPI(pc, action, b)
	writeJSON(w, http.StatusCreated, apiBill(b, false))
	return nil
}

// apiEditBill : le dernier enregistrement gagne. Seuls les champs envoyés changent ; deleted:false sort de la corbeille.
func (s *server) apiEditBill(w http.ResponseWriter, r *http.Request, c apiCtx) error {
	p, ok, err := s.apiProj(w, r, c, levelParticipant)
	if !ok || err != nil {
		return err
	}
	b, err := s.st.Bill(p.ID, pathID(r, "bid"))
	if errors.Is(err, errNotFound) {
		apiError(w, http.StatusNotFound, "expense not found")
		return nil
	} else if err != nil {
		return err
	}
	in, ok := readBillInput(w, r)
	if !ok {
		return nil
	}
	wasDeleted := b.Deleted != 0
	owers, msg, err := s.apiApplyBill(&b, in, false)
	if err != nil {
		return err
	}
	if msg != "" {
		apiError(w, http.StatusUnprocessableEntity, msg)
		return nil
	}
	if p.DeletionDisabled && b.Deleted != 0 && !wasDeleted {
		apiError(w, http.StatusForbidden, "this project does not allow deleting expenses")
		return nil
	}
	b.LastChanged = s.now()
	if err := s.st.SaveBill(&b, owers); err != nil {
		return err
	}
	if b, err = s.st.Bill(p.ID, b.ID); err != nil {
		return err
	}
	pc, err := s.apiPctx(c, p.ID)
	if err != nil {
		return err
	}
	action := "edit"
	if b.Deleted != 0 && !wasDeleted {
		action = "trash"
	}
	s.recordAPI(pc, action, b)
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
		pc, err := s.apiPctx(c, p.ID)
		if err != nil {
			return err
		}
		s.recordAPI(pc, "trash", b)
	}
	w.WriteHeader(http.StatusNoContent)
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
	http.ServeContent(w, r, "", time.Time{}, f)
	return nil
}

// apiPutPiece reçoit le fichier tel quel dans le corps ; son nom d'origine vient de ?name=.
func (s *server) apiPutPiece(w http.ResponseWriter, r *http.Request, c apiCtx) error {
	p, b, ok, err := s.apiLiveBill(w, r, c, levelParticipant)
	if !ok || err != nil {
		return err
	}
	if p.DeletionDisabled {
		// Remplacer détruit l'ancienne pièce : interdit comme la suppression d'une dépense.
		if cur, err := s.st.Attachment(p.ID, b.ID); err != nil {
			return err
		} else if cur != nil {
			apiError(w, http.StatusForbidden, "this project does not allow replacing an attachment")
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
	pc, err := s.apiPctx(c, p.ID)
	if err != nil {
		return err
	}
	who := pc.uid
	if who == "" {
		who = pc.actor
	}
	s.record(&p, who, "attach", billLine(b), false)
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *server) apiDeletePiece(w http.ResponseWriter, r *http.Request, c apiCtx) error {
	p, b, ok, err := s.apiLiveBill(w, r, c, levelParticipant)
	if !ok || err != nil {
		return err
	}
	if p.DeletionDisabled {
		apiError(w, http.StatusForbidden, "this project does not allow removing an attachment")
		return nil
	}
	old, err := s.st.DropAttachment(p.ID, b.ID)
	if err != nil {
		return err
	}
	if old != "" {
		s.st.removePieces([]string{old})
		if err := s.st.TouchBill(p.ID, b.ID, s.now()); err != nil {
			return err
		}
		pc, err := s.apiPctx(c, p.ID)
		if err != nil {
			return err
		}
		who := pc.uid
		if who == "" {
			who = pc.actor
		}
		s.record(&p, who, "detach", billLine(b), false)
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

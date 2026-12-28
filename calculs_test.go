package main

// Comparaison sur des cas inventés (graines fixes) : le calcul du serveur contre un calcul exact en fractions, et, par
// android/app/src/test/resources/calculs.json, l'appli contre le serveur (AccordServeurTest.kt).
// Après un changement voulu du calcul : go test -run Accord -accord

import (
	"bytes"
	"encoding/json"
	"flag"
	"math"
	"math/big"
	"math/rand"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

var writeAccord = flag.Bool("accord", false, "réécrire le jeu de cas partagé avec l'appli")

// randomProject : 2 à 6 personnes, poids égaux ou non (nul compris), montants au centime, des petits, des énormes et des
// négatifs, des remboursements.
func randomProject(r *rand.Rand) ([]Member, []Bill) {
	var members []Member
	uneven := r.Intn(3) == 0
	for i := range 2 + r.Intn(5) {
		w := 1.0
		if uneven {
			w = []float64{0, 1, 2, 0.5, 1.5, 3, 0.1, 7}[r.Intn(8)]
		}
		members = append(members, Member{ID: int64(i + 1), Weight: w, Activated: r.Intn(6) > 0})
	}
	var bills []Bill
	for j := range 1 + r.Intn(60) {
		c := int64(1 + r.Intn(20000))
		switch r.Intn(20) {
		case 0:
			c = int64(1 + r.Intn(5))
		case 1:
			c = 10_000_000 + r.Int63n(90_000_000)
		case 2:
			c = -c
		}
		b := Bill{ID: int64(j + 1), Amount: float64(c) / 100, Timestamp: int64(1_700_000_000 + j*3600), PayerID: int64(1 + r.Intn(len(members)))}
		for _, m := range members {
			if r.Intn(3) > 0 {
				b.OwerIDs = append(b.OwerIDs, m.ID)
			}
		}
		if len(b.OwerIDs) == 0 {
			b.OwerIDs = []int64{members[0].ID}
		}
		if r.Intn(10) == 0 {
			b.CategoryID = categoryReimburse
		}
		bills = append(bills, b)
	}
	return members, bills
}

func exactBalances(members []Member, bills []Bill) map[int64]*big.Rat {
	bal, weight := map[int64]*big.Rat{}, map[int64]*big.Rat{}
	for _, m := range members {
		w := m.Weight
		if w == 0 {
			w = 1
		}
		bal[m.ID], weight[m.ID] = new(big.Rat), big.NewRat(int64(math.Round(w*10)), 10)
	}
	for _, b := range bills {
		amount := big.NewRat(int64(math.Round(b.Amount*100)), 100)
		bal[b.PayerID].Add(bal[b.PayerID], amount)
		shares := new(big.Rat)
		for _, o := range b.OwerIDs {
			shares.Add(shares, weight[o])
		}
		for _, o := range b.OwerIDs {
			part := new(big.Rat).Mul(amount, weight[o])
			bal[o].Sub(bal[o], part.Quo(part, shares))
		}
	}
	return bal
}

// exactCents : au centime le plus proche, le demi vers zéro.
func exactCents(v *big.Rat) int64 {
	n := new(big.Int).Mul(new(big.Int).Abs(v.Num()), big.NewInt(200))
	n.Add(n, v.Denom()).Sub(n, big.NewInt(1))
	c := n.Quo(n, new(big.Int).Mul(v.Denom(), big.NewInt(2))).Int64()
	return c * int64(v.Sign())
}

func payPlan(members []Member, bills []Bill) ([]Bill, []planRow) {
	plan := settlePlan(Balances(members, bills), members)
	for _, t := range plan {
		bills = append(bills, Bill{Amount: t.Amount, PayerID: t.From, OwerIDs: []int64{t.To}, CategoryID: categoryReimburse})
	}
	return bills, plan
}

func TestCalculsContreFractions(t *testing.T) {
	r := rand.New(rand.NewSource(1))
	for it := range 5000 {
		members, bills := randomProject(r)
		got, want := Balances(members, bills), exactBalances(members, bills)
		sum, zero := 0.0, new(big.Rat)
		for _, m := range members {
			exact, _ := want[m.ID].Float64()
			if math.Abs(got[m.ID]-exact) > 1e-7 {
				t.Fatalf("cas %d : solde %v, exact %v", it, got[m.ID], exact)
			}
			if c := balanceCents(got[m.ID]); c != exactCents(want[m.ID]) {
				t.Fatalf("cas %d : solde affiché %d centimes, exact %s", it, c, want[m.ID].FloatString(8))
			}
			sum += got[m.ID]
			zero.Add(zero, want[m.ID])
		}
		if math.Abs(sum) > 1e-6 || zero.Sign() != 0 {
			t.Fatalf("cas %d : la somme des soldes vaut %v (%s en exact)", it, sum, zero)
		}
		// Le plan payé, plus personne n'a rien à rembourser ; il reste au plus un centime d'arrondi par autre personne.
		after, plan := payPlan(members, bills)
		if len(plan) >= len(members) {
			t.Fatalf("cas %d : %d remboursements pour %d personnes", it, len(plan), len(members))
		}
		after, again := payPlan(members, after)
		if len(again) > 0 {
			if _, third := payPlan(members, after); len(third) > 0 {
				t.Fatalf("cas %d : le plan ne se termine pas : %v puis %v", it, again, third)
			}
		}
		for id, v := range Balances(members, after) {
			if c := balanceCents(v); c < -int64(len(members)-1) || c > int64(len(members)-1) {
				t.Fatalf("cas %d : après le plan, %d garde %v", it, id, v)
			}
		}
		// À deux et à parts égales : la même somme des deux côtés, et rien après un seul remboursement.
		if len(members) == 2 && members[0].Weight == members[1].Weight {
			once, _ := payPlan(members, bills)
			left := Balances(members, once)
			if balanceCents(got[1]) != -balanceCents(got[2]) || balanceCents(left[1]) != 0 || balanceCents(left[2]) != 0 {
				t.Fatalf("cas %d : à deux, %v puis %v", it, got, left)
			}
		}
	}
}

func TestPourcentagesContreCentimes(t *testing.T) {
	r := rand.New(rand.NewSource(2))
	for it := range 20000 {
		var members []Member
		pct, left := map[int64]float64{}, 10000
		n := 2 + r.Intn(8)
		for i := range n {
			id := int64(i + 1)
			members = append(members, Member{ID: id})
			p := left
			if i < n-1 {
				p = r.Intn(left + 1)
				if r.Intn(2) == 0 {
					p = min(left, 10000/n)
				}
			}
			left -= p
			pct[id] = float64(p) / 100
		}
		total := int64(1 + r.Intn(100))
		if it%2 == 0 {
			total = 1 + r.Int63n(100_000_000)
		}
		sum := int64(0)
		for id, v := range pctToAmounts(members, pct, float64(total)/100) {
			c := int64(math.Round(v * 100))
			if sum += c; c < 0 {
				t.Fatalf("cas %d : part négative %v pour %d (%v de %d centimes)", it, v, id, pct, total)
			}
		}
		if sum != total {
			t.Fatalf("cas %d : les parts font %d centimes, pas %d (%v)", it, sum, total, pct)
		}
	}
}

// Les échéances au mois et à l'an, contre un calendrier compté à part : le jour d'origine, ou le dernier du mois.
func TestRepetitionsContreCalendrier(t *testing.T) {
	r := rand.New(rand.NewSource(3))
	for it := range 500 {
		start := time.Date(2020+r.Intn(10), time.Month(1+r.Intn(12)), 1, 12, 0, 0, 0, time.Local)
		day := 1 + r.Intn(start.AddDate(0, 1, -1).Day())
		start = start.AddDate(0, 0, day-1)
		b := Bill{Repeat: []string{"m", "y"}[r.Intn(2)], RepeatFreq: int64(1 + r.Intn(5)), Timestamp: start.Unix()}
		step := int(b.RepeatFreq)
		if b.Repeat == "y" {
			step *= 12
		}
		for k := 1; k <= 30; k++ {
			first := time.Date(start.Year(), start.Month()+time.Month(k*step), 1, 12, 0, 0, 0, time.Local)
			want := first.AddDate(0, 0, min(day, first.AddDate(0, 1, -1).Day())-1)
			got, ok := nextRepeat(b)
			if !ok || !got.Equal(want) {
				t.Fatalf("cas %d, échéance %d depuis %s : %s, attendu %s", it, k, start.Format("2006-01-02"), got, want)
			}
			b.RepeatDay, b.Timestamp = wantedDay(b), got.Unix()
		}
	}
}

// Un projet exporté puis réimporté garde ses soldes, à travers les pages du site.
func TestExportImportSoldes(t *testing.T) {
	srv, _ := setup(t)
	srv.userHeader = "Remote-User"
	alice := browser{t, srv.routes(), "alice"}
	r := rand.New(rand.NewSource(4))
	for it := range 30 {
		members, bills := randomProject(r)
		pid := "p" + itoa(int64(it))
		uid := "alice"
		if err := srv.st.SaveProject(&Project{ID: pid, Name: pid, UserID: &uid, CategorySort: "a", PaymentModeSort: "a", AutoEx: "n"}, true); err != nil {
			t.Fatal(err)
		}
		ids := map[int64]int64{}
		for _, m := range members {
			nm := Member{ProjectID: pid, Name: "n" + itoa(m.ID), Weight: max(m.Weight, 1), Activated: m.Activated}
			if err := srv.st.SaveMember(&nm); err != nil {
				t.Fatal(err)
			}
			ids[m.ID] = nm.ID
		}
		for _, b := range bills {
			nb := Bill{ProjectID: pid, Amount: b.Amount, Timestamp: b.Timestamp, PayerID: ids[b.PayerID], CategoryID: b.CategoryID, PaymentMode: "n", Repeat: "n", RepeatFreq: 1, Deleted: int64(r.Intn(8) / 7)}
			owers := []int64{}
			for _, o := range b.OwerIDs {
				owers = append(owers, ids[o])
			}
			if err := srv.st.SaveBill(&nb, owers); err != nil {
				t.Fatal(err)
			}
		}
		if rec := alice.upload(alice.do("GET", "/p/"+url.PathEscape(pid)+"/export.json", nil).Body.Bytes()); rec.Code != http.StatusSeeOther {
			t.Fatalf("cas %d : import refusé, code %d", it, rec.Code)
		}
		copies, err := srv.st.ProjectIDsOf("alice")
		if err != nil {
			t.Fatal(err)
		}
		copyID := pid + "-2"
		if !slices.Contains(copies, copyID) {
			t.Fatalf("cas %d : copie %s introuvable dans %v", it, copyID, copies)
		}
		byName := func(id string) map[string]int64 {
			bal, ms, err := srv.balances(id)
			if err != nil {
				t.Fatal(err)
			}
			out := map[string]int64{}
			for _, m := range ms {
				out[m.Name] = balanceCents(bal[m.ID])
			}
			return out
		}
		was, is := byName(pid), byName(copyID)
		for name, c := range was {
			if is[name] != c {
				t.Fatalf("cas %d : %s avait %d centimes, la copie %d", it, name, c, is[name])
			}
		}
	}
}

type accordMember struct {
	ID      int64   `json:"id"`
	Weight  float64 `json:"weight"`
	Balance int64   `json:"balance"` // centimes affichés
}

type accordBill struct {
	Amount   float64 `json:"amount"`
	Payer    int64   `json:"payer"`
	Owers    []int64 `json:"owers"`
	Category int64   `json:"category"`
}

type accordCase struct {
	Members []accordMember `json:"members"`
	Bills   []accordBill   `json:"bills"`
	Plan    [][3]int64     `json:"plan"` // de, à, centimes
}

type accordPercent struct {
	Total int64     `json:"total"`
	Pct   []float64 `json:"pct"`
	Cents []int64   `json:"cents"`
}

type accordRepeat struct {
	From   string   `json:"from"`
	Repeat string   `json:"repeat"`
	Freq   int64    `json:"freq"`
	Next   []string `json:"next"`
}

func TestAccordAppli(t *testing.T) {
	const file = "android/app/src/test/resources/calculs.json"
	r := rand.New(rand.NewSource(5))
	var f struct {
		Cases   []accordCase    `json:"cases"`
		Percent []accordPercent `json:"percent"`
		Repeats []accordRepeat  `json:"repeats"`
	}
	for len(f.Cases) < 60 {
		members, bills := randomProject(r)
		if len(bills) > 12 {
			bills = bills[:12]
		}
		c := accordCase{Plan: [][3]int64{}}
		bal := Balances(members, bills)
		for _, m := range members {
			c.Members = append(c.Members, accordMember{m.ID, m.Weight, balanceCents(bal[m.ID])})
		}
		for _, b := range bills {
			c.Bills = append(c.Bills, accordBill{b.Amount, b.PayerID, b.OwerIDs, b.CategoryID})
		}
		for _, p := range settlePlan(bal, members) {
			c.Plan = append(c.Plan, [3]int64{p.From, p.To, int64(math.Round(p.Amount * 100))})
		}
		f.Cases = append(f.Cases, c)
	}
	for len(f.Percent) < 40 {
		n := 2 + r.Intn(6)
		c := accordPercent{Total: 1 + r.Int63n([]int64{10, 100_000}[r.Intn(2)])}
		var members []Member
		pct, left := map[int64]float64{}, 10000
		for i := range n {
			p := left
			if i < n-1 {
				p = min(left, []int{10000 / n, r.Intn(left + 1)}[r.Intn(2)])
			}
			left -= p
			members = append(members, Member{ID: int64(i + 1)})
			pct[int64(i+1)], c.Pct = float64(p)/100, append(c.Pct, float64(p)/100)
		}
		out := pctToAmounts(members, pct, float64(c.Total)/100)
		for _, m := range members {
			c.Cents = append(c.Cents, int64(math.Round(out[m.ID]*100)))
		}
		f.Percent = append(f.Percent, c)
	}
	for len(f.Repeats) < 40 {
		// Midi à Paris ou presque : la date ne dépend pas du fuseau de la machine.
		start := time.Date(2024, 1, 1, 12, 0, 0, 0, time.Local).AddDate(0, 0, r.Intn(800))
		c := accordRepeat{From: start.Format("2006-01-02"), Repeat: []string{"d", "w", "b", "s", "m", "y"}[r.Intn(6)], Freq: int64(1 + r.Intn(4))}
		b := Bill{Repeat: c.Repeat, RepeatFreq: c.Freq, Timestamp: start.Unix()}
		for range 8 {
			next, _ := nextRepeat(b)
			c.Next = append(c.Next, next.Format("2006-01-02"))
			b.RepeatDay, b.Timestamp = wantedDay(b), next.Unix()
		}
		f.Repeats = append(f.Repeats, c)
	}
	got, err := json.Marshal(f)
	if err != nil {
		t.Fatal(err)
	}
	got = append(got, '\n')
	if *writeAccord {
		if err := os.WriteFile(file, got, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if want, err := os.ReadFile(file); err != nil || !bytes.Equal(got, want) {
		t.Fatalf("le calcul du serveur ne correspond plus à %s (%v) : si c'est voulu, go test -run Accord -accord, et l'appli doit suivre", file, err)
	}
}

// Écriture attendue aussi côté appli (AccordServeurTest.kt) : un demi-centime vers zéro pour un solde, comme les montants
// ordinaires du serveur pour le reste.
func TestSoldesDemiCentime(t *testing.T) {
	for in, want := range map[float64]string{12.345: "+ 12,34 €", -12.345: "− 12,34 €", 2.01 - 2.01/2: "+ 1,00 €", 0.005: "0,00 €", 0.0051: "+ 0,01 €"} {
		if got := strings.ReplaceAll(signed(in), "\u00a0", " "); got != want {
			t.Errorf("signed(%v) = %q, attendu %q", in, got, want)
		}
	}
}

// Parts perso : le reste enregistré est au centime, pas la différence brute de deux flottants (0,30 − 0,10).
func TestPartsPersoResteAuCentime(t *testing.T) {
	srv, _ := setup(t)
	srv.userHeader = "Remote-User"
	alice := browser{t, srv.routes(), "alice"}
	uid := "alice"
	if err := srv.st.SaveProject(&Project{ID: "perso", Name: "perso", UserID: &uid, CategorySort: "a", PaymentModeSort: "a", AutoEx: "n"}, true); err != nil {
		t.Fatal(err)
	}
	m := Member{ProjectID: "perso", Name: "a", Weight: 1, Activated: true}
	if err := srv.st.SaveMember(&m); err != nil {
		t.Fatal(err)
	}
	id := itoa(m.ID)
	alice.post("/p/perso/ajouter", url.Values{"amount": {"0,30"}, "what": {"x"}, "payer": {id}, "for": {id}, "date": {"2026-01-01"},
		"split": {"perso"}, "part-" + id: {"0,10"}})
	bills, err := srv.st.Bills("perso", BillFilter{})
	if err != nil {
		t.Fatal(err)
	}
	var got []float64
	for _, b := range bills {
		got = append(got, b.Amount)
	}
	slices.Sort(got)
	if !slices.Equal(got, []float64{0.1, 0.2}) {
		t.Errorf("montants enregistrés %v, attendu [0.1 0.2]", got)
	}
}

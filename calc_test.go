package main

import (
	"math"
	"testing"
)

func near(a, b float64) bool { return math.Abs(a-b) < 1e-9 }

func TestBalances(t *testing.T) {
	members := []Member{{ID: 1, Weight: 1}, {ID: 2, Weight: 2}, {ID: 3, Weight: 0}}
	bills := []Bill{
		{Amount: 40, PayerID: 1, OwerIDs: []int64{1, 2, 3}}, // poids 1, 2 et 0 (compté 1) : parts 10, 20, 10
		{Amount: 9, PayerID: 2, OwerIDs: []int64{1, 99}},    // 99 n'existe plus : tout pour 1
		{Amount: 5, PayerID: 99, OwerIDs: []int64{3}},       // payeur disparu : seul le débit compte
	}
	got := Balances(members, bills)
	want := map[int64]float64{1: 40 - 10 - 9, 2: 9 - 20, 3: -10 - 5}
	for id, w := range want {
		if !near(got[id], w) {
			t.Errorf("solde de %d = %v, attendu %v", id, got[id], w)
		}
	}
	if len(got) != 3 {
		t.Errorf("membres inconnus dans les soldes : %v", got)
	}
}

func TestBalancesThirds(t *testing.T) {
	members := []Member{{ID: 1, Weight: 1}, {ID: 2, Weight: 1}, {ID: 3, Weight: 1}}
	got := Balances(members, []Bill{{Amount: 10, PayerID: 1, OwerIDs: []int64{1, 2, 3}}})
	if sum := got[1] + got[2] + got[3]; math.Abs(sum) > 1e-9 {
		t.Errorf("la somme des soldes vaut %v, attendu 0", sum)
	}
	if !near(got[2], -10.0/3) {
		t.Errorf("part non arrondie attendue, obtenu %v", got[2])
	}
}

func TestSettle(t *testing.T) {
	// Le plus gros débiteur (3) paie le plus gros créditeur (1), puis on recommence.
	bal := map[int64]float64{1: 50, 2: 10, 3: -45, 4: -15}
	got := Settle(bal, []int64{1, 2, 3, 4})
	want := []Transfer{{3, 1, 45}, {4, 2, 10}, {4, 1, 5}}
	if len(got) != len(want) {
		t.Fatalf("plan = %v, attendu %v", got, want)
	}
	for i := range want {
		if got[i].From != want[i].From || got[i].To != want[i].To || !near(got[i].Amount, want[i].Amount) {
			t.Errorf("transfert %d = %v, attendu %v", i, got[i], want[i])
		}
	}
	after := map[int64]float64{}
	for id, v := range bal {
		after[id] = v
	}
	for _, tr := range got {
		after[tr.From] += tr.Amount
		after[tr.To] -= tr.Amount
	}
	for id, v := range after {
		if !near(v, 0) {
			t.Errorf("après le plan, %d reste à %v", id, v)
		}
	}
	if Settle(map[int64]float64{1: 0, 2: 0}, []int64{1, 2}) != nil {
		t.Error("personne ne doit rien : plan nil attendu")
	}
	// Un membre à zéro n'entre pas dans le plan, même quand les soldes ne se compensent pas.
	for _, bal := range []map[int64]float64{{1: 0, 2: -5}, {1: 5, 2: 0}} {
		if got := Settle(bal, []int64{1, 2}); got != nil {
			t.Errorf("%v : plan = %v, attendu nil", bal, got)
		}
	}
}

func TestSettleTies(t *testing.T) {
	// À égalité, Cospend prend le dernier créditeur et le dernier débiteur de la liste.
	got := Settle(map[int64]float64{1: 10, 2: 10, 3: -10, 4: -10}, []int64{1, 2, 3, 4})
	if len(got) != 2 || got[0].From != 3 || got[0].To != 2 || got[1].From != 4 || got[1].To != 1 {
		t.Errorf("plan à égalité = %v", got)
	}
}

func TestSettleCentered(t *testing.T) {
	got := SettleCentered(map[int64]float64{1: 5, 2: -20, 3: 15}, []int64{1, 2, 3}, 1)
	if len(got) != 2 || got[0] != (Transfer{2, 1, 20}) || got[1] != (Transfer{1, 3, 15}) {
		t.Errorf("plan centré = %v", got)
	}
	// Moins d'un euro compte ; un membre à zéro ne paie ni ne reçoit rien.
	got = SettleCentered(map[int64]float64{1: 0.25, 2: -0.5, 3: 0.25, 4: 0}, []int64{1, 2, 3, 4}, 1)
	if len(got) != 2 || got[0] != (Transfer{2, 1, 0.5}) || got[1] != (Transfer{1, 3, 0.25}) {
		t.Errorf("plan centré, petites sommes = %v", got)
	}
}

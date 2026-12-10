package main

import "math"

// Balances reproduit le calcul de Cospend : le payeur est crédité du montant, chaque
// bénéficiaire est débité de montant ÷ somme des poids × son poids. Le poids est celui
// du membre aujourd'hui (pas celui du jour de la dépense), un poids nul compte pour 1,
// et rien n'est arrondi. Les dépenses en corbeille sont à écarter par l'appelant.
func Balances(members []Member, bills []Bill) map[int64]float64 {
	weight := make(map[int64]float64, len(members))
	bal := make(map[int64]float64, len(members))
	for _, m := range members {
		w := m.Weight
		if w == 0 {
			w = 1
		}
		weight[m.ID] = w
		bal[m.ID] = 0
	}
	for _, b := range bills {
		if _, ok := bal[b.PayerID]; ok {
			bal[b.PayerID] += b.Amount
		}
		shares := 0.0
		for _, o := range b.OwerIDs {
			shares += weight[o] // 0 si le membre n'existe plus : ignoré, comme la jointure de Cospend
		}
		for _, o := range b.OwerIDs {
			if w, ok := weight[o]; ok {
				bal[o] -= b.Amount / shares * w
			}
		}
	}
	return bal
}

type Transfer struct {
	From, To int64
	Amount   float64
}

type memberBalance struct {
	id int64
	v  float64
}

// insertSorted range e dans res comme le fait Cospend : croissant, un égal après les
// égaux ; ou, en sens inverse, décroissant, un égal avant les égaux. L'ordre des égalités
// décide de qui rembourse qui : il doit rester le même pour proposer le même plan.
func insertSorted(res []memberBalance, e memberBalance, reverse bool) []memberBalance {
	i := 0
	for i < len(res) && ((reverse && e.v < res[i].v) || (!reverse && e.v >= res[i].v)) {
		i++
	}
	res = append(res, memberBalance{})
	copy(res[i+1:], res[i:])
	res[i] = e
	return res
}

func sortBalances(in []memberBalance, reverse bool) []memberBalance {
	out := make([]memberBalance, 0, len(in))
	for _, e := range in {
		out = insertSorted(out, e, reverse)
	}
	return out
}

// Settle rend le plan de remboursement de Cospend : à chaque tour, le plus gros débiteur
// paie le plus gros créditeur. order donne l'ordre de parcours des membres. Rend nil
// quand personne ne doit rien.
func Settle(bal map[int64]float64, order []int64) []Transfer {
	var cred, deb []memberBalance
	for _, id := range order {
		if v := bal[id]; v > 0 {
			cred = append(cred, memberBalance{id, v})
		} else if v < 0 {
			deb = append(deb, memberBalance{id, v})
		}
	}
	var out []Transfer
	for len(cred) > 0 && len(deb) > 0 {
		cred, deb = sortBalances(cred, false), sortBalances(deb, true)
		d, c := deb[len(deb)-1], cred[len(cred)-1]
		deb, cred = deb[:len(deb)-1], cred[:len(cred)-1]
		amount := math.Min(math.Abs(d.v), math.Abs(c.v))
		out = append(out, Transfer{From: d.id, To: c.id, Amount: amount})
		if nd := d.v + amount; nd < 0 {
			deb = append(deb, memberBalance{d.id, nd})
		}
		if nc := c.v - amount; nc > 0 {
			cred = append(cred, memberBalance{c.id, nc})
		}
	}
	return out
}

// SettleCentered fait passer tous les remboursements par un seul membre.
func SettleCentered(bal map[int64]float64, order []int64, center int64) []Transfer {
	out := []Transfer{}
	for _, id := range order {
		if v := bal[id]; id == center {
			continue
		} else if v > 0 {
			out = append(out, Transfer{From: center, To: id, Amount: v})
		} else if v < 0 {
			out = append(out, Transfer{From: id, To: center, Amount: -v})
		}
	}
	return out
}

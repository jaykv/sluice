package prove

import (
	"math/big"
	"slices"
)

// linear is c + the sum of its terms. As a constraint it means: this is at most 0.
type linear struct {
	terms map[string]*big.Int
	c     *big.Int
}

func constant(value *big.Int) linear { return linear{map[string]*big.Int{}, value} }
func number(value int64) linear      { return constant(big.NewInt(value)) }
func variable(name string) linear {
	return linear{map[string]*big.Int{name: big.NewInt(1)}, new(big.Int)}
}

func (l linear) isConstant() bool { return len(l.terms) == 0 }

func (l linear) scale(by *big.Int) linear {
	out := constant(new(big.Int).Mul(l.c, by))
	if by.Sign() != 0 {
		for name, factor := range l.terms {
			out.terms[name] = new(big.Int).Mul(factor, by)
		}
	}
	return out
}

func (l linear) plus(other linear) linear {
	out := constant(new(big.Int).Add(l.c, other.c))
	for _, side := range []linear{l, other} {
		for name, factor := range side.terms {
			sum := new(big.Int).Set(factor)
			if have, ok := out.terms[name]; ok {
				sum.Add(sum, have)
			}
			if sum.Sign() == 0 {
				delete(out.terms, name)
			} else {
				out.terms[name] = sum
			}
		}
	}
	return out
}

func (l linear) negate() linear            { return l.scale(big.NewInt(-1)) }
func (l linear) minus(other linear) linear { return l.plus(other.negate()) }
func (l linear) value(at map[string]*big.Int) *big.Int {
	sum := new(big.Int).Set(l.c)
	for name, factor := range l.terms {
		if have, ok := at[name]; ok {
			sum.Add(sum, new(big.Int).Mul(factor, have))
		}
	}
	return sum
}

// tighten divides out the common factor of the terms. Over integers the constant may then round
// up, which cuts off corners that hold no integer point.
func (l linear) tighten() linear {
	if l.isConstant() {
		return l
	}
	common := new(big.Int)
	for _, factor := range l.terms {
		common.GCD(nil, nil, common, new(big.Int).Abs(factor))
	}
	if common.IsInt64() && common.Int64() == 1 {
		return l
	}
	out := constant(ceil(l.c, common))
	for name, factor := range l.terms {
		out.terms[name] = new(big.Int).Quo(factor, common)
	}
	return out
}

func floor(a, positive *big.Int) *big.Int { return new(big.Int).Div(a, positive) } // Euclidean
func ceil(a, positive *big.Int) *big.Int {
	return new(big.Int).Neg(floor(new(big.Int).Neg(a), positive))
}

type answer int

const (
	impossible answer = iota // no integers satisfy the constraints: this is what proves a claim
	possible                 // these integers do, and they were checked
	undecided                // neither was shown
)

const maxConstraints = 20_000

// solve looks for integers that make every constraint at most 0.
//
// It eliminates one variable at a time (Fourier-Motzkin): each step keeps only consequences of
// the constraints, so reaching a contradiction proves there is no solution. The other way round
// may fail over integers, so a solution is built, checked against every constraint, and otherwise
// the answer is undecided.
func solve(constraints []linear) (answer, map[string]*big.Int) {
	type step struct {
		name  string
		about []linear
	}
	var steps []step
	now := make([]linear, len(constraints))
	for i, l := range constraints {
		now[i] = l.tighten()
	}
	for {
		names := map[string][2]int{} // how many bound it from below, from above
		exact := map[string][2]bool{}
		for _, l := range now {
			if l.isConstant() {
				if l.c.Sign() > 0 {
					return impossible, nil
				}
				continue
			}
			for name, factor := range l.terms {
				count, unit := names[name], exact[name]
				if _, seen := exact[name]; !seen {
					unit = [2]bool{true, true}
				}
				side := 0
				if factor.Sign() > 0 {
					side = 1
				}
				count[side]++
				unit[side] = unit[side] && new(big.Int).Abs(factor).IsInt64() && new(big.Int).Abs(factor).Int64() == 1
				names[name], exact[name] = count, unit
			}
		}
		if len(names) == 0 {
			break
		}
		// Prefer a variable whose elimination loses nothing over integers, then the cheapest.
		best, bestCost := "", 0
		for name, count := range names {
			cost := count[0]*count[1] - count[0] - count[1]
			if !exact[name][0] && !exact[name][1] {
				cost += 1_000_000
			}
			if best == "" || cost < bestCost || cost == bestCost && name < best {
				best, bestCost = name, cost
			}
		}
		var below, above, next []linear
		for _, l := range now {
			switch factor, ok := l.terms[best]; {
			case !ok:
				next = append(next, l)
			case factor.Sign() < 0:
				below = append(below, l)
			default:
				above = append(above, l)
			}
		}
		steps = append(steps, step{best, append(slices.Clone(below), above...)})
		for _, low := range below {
			for _, high := range above {
				a, b := new(big.Int).Neg(low.terms[best]), high.terms[best]
				next = append(next, low.scale(b).plus(high.scale(a)).tighten())
			}
		}
		if len(next) > maxConstraints {
			return undecided, nil
		}
		now = next
	}

	at := map[string]*big.Int{}
	for _, s := range slices.Backward(steps) {
		var low, high *big.Int
		for _, l := range s.about {
			factor := l.terms[s.name]
			rest := linear{map[string]*big.Int{}, l.c}
			for name, other := range l.terms {
				if name != s.name {
					rest.terms[name] = other
				}
			}
			value := rest.value(at)
			if factor.Sign() < 0 {
				if bound := ceil(value, new(big.Int).Neg(factor)); low == nil || bound.Cmp(low) > 0 {
					low = bound
				}
			} else if bound := floor(new(big.Int).Neg(value), factor); high == nil || bound.Cmp(high) < 0 {
				high = bound
			}
		}
		pick := new(big.Int) // as close to 0 as the bounds allow, so counterexamples read well
		if low != nil && pick.Cmp(low) < 0 {
			pick.Set(low)
		}
		if high != nil && pick.Cmp(high) > 0 {
			pick.Set(high)
		}
		at[s.name] = pick
	}
	for _, l := range constraints {
		if l.value(at).Sign() > 0 {
			return undecided, nil
		}
	}
	return possible, at
}

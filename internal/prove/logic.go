package prove

import (
	"errors"
	"math/big"
)

// formula is a truth value over linear constraints.
type formula interface{ not() formula }

type truth bool
type atMostZero struct{ linear }
type all []formula  // and
type any_ []formula // or

func (t truth) not() formula      { return !t }
func (a atMostZero) not() formula { return atMostZeroOf(number(1).minus(a.linear)) } // integers: > 0 is >= 1
func (a all) not() formula {
	var out any_
	for _, part := range a {
		out = append(out, part.not())
	}
	return out
}
func (o any_) not() formula {
	var out all
	for _, part := range o {
		out = append(out, part.not())
	}
	return out
}

func atMostZeroOf(l linear) formula {
	if l.isConstant() {
		return truth(l.c.Sign() <= 0)
	}
	return atMostZero{l}
}

func less(a, b linear) formula   { return atMostZeroOf(a.minus(b).plus(number(1))) }
func atMost(a, b linear) formula { return atMostZeroOf(a.minus(b)) }
func equal(a, b linear) formula  { return and(atMost(a, b), atMost(b, a)) }

func and(parts ...formula) formula {
	var out all
	for _, part := range parts {
		switch p := part.(type) {
		case truth:
			if !p {
				return truth(false)
			}
		case all:
			out = append(out, p...)
		default:
			out = append(out, part)
		}
	}
	if len(out) == 0 {
		return truth(true)
	}
	return out
}

func or(parts ...formula) formula {
	var out any_
	for _, part := range parts {
		switch p := part.(type) {
		case truth:
			if p {
				return truth(true)
			}
		case any_:
			out = append(out, p...)
		default:
			out = append(out, part)
		}
	}
	if len(out) == 0 {
		return truth(false)
	}
	return out
}

var errTooBig = errors.New("too many cases to decide")

const maxCases = 50_000

// cases spreads a formula into alternatives, each a set of constraints that hold together.
func cases(f formula) ([][]linear, error) {
	switch f := f.(type) {
	case truth:
		if f {
			return [][]linear{nil}, nil
		}
		return nil, nil
	case atMostZero:
		return [][]linear{{f.linear}}, nil
	case any_:
		var out [][]linear
		for _, part := range f {
			more, err := cases(part)
			if err != nil {
				return nil, err
			}
			out = append(out, more...)
		}
		if len(out) > maxCases {
			return nil, errTooBig
		}
		return out, nil
	case all:
		out := [][]linear{nil}
		for _, part := range f {
			more, err := cases(part)
			if err != nil {
				return nil, err
			}
			if len(out)*len(more) > maxCases {
				return nil, errTooBig
			}
			var next [][]linear
			for _, left := range out {
				for _, right := range more {
					next = append(next, append(append([]linear(nil), left...), right...))
				}
			}
			out = next
		}
		return out, nil
	}
	panic("unknown formula")
}

// satisfy looks for integers that make a formula true.
func satisfy(f formula) (answer, map[string]*big.Int) {
	alternatives, err := cases(f)
	if err != nil {
		return undecided, nil
	}
	result := impossible
	for _, constraints := range alternatives {
		switch got, at := solve(constraints); got {
		case possible:
			return possible, at
		case undecided:
			result = undecided
		}
	}
	return result, nil
}

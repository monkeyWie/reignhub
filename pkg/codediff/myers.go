package codediff

// myers implements Eugene Myers' O((N+M)D) linear-space divide-and-conquer
// diff algorithm (Myers 1986, Section 4b) over interned line IDs.
//
// Each recursive call trims identical prefixes/suffixes first, then locates
// the middle snake using reusable forward/reverse frontier arrays with zero
// per-step heap allocations. If a slice exceeds maxEditHalfSteps (pathological
// rewritten inputs), it falls back cleanly to replacing that slice so latency
// stays strictly bounded.

const maxEditHalfSteps = 4096

type diffOp struct {
	tag    byte // 'e' equal, 'd' delete, 'i' insert
	i1, i2 int  // indices in a (relative to trimmed middle)
	j1, j2 int  // indices in b (relative to trimmed middle)
}

type myersSolver struct {
	a, b []uint32
	vf   []int
	vr   []int
	ops  []diffOp
}

func computeMyers(aLines, bLines []string) []diffOp {
	ids := make(map[string]uint32, min(len(aLines)+len(bLines), 16384))
	intern := func(lines []string) []uint32 {
		out := make([]uint32, len(lines))
		for i, s := range lines {
			id, ok := ids[s]
			if !ok {
				id = uint32(len(ids) + 1)
				ids[s] = id
			}
			out[i] = id
		}
		return out
	}
	a, b := intern(aLines), intern(bLines)
	maxD := min((len(a)+len(b)+1)/2+1, maxEditHalfSteps)
	size := 2*maxD + 3
	s := myersSolver{
		a:  a,
		b:  b,
		vf: make([]int, size),
		vr: make([]int, size),
	}
	s.solve(0, len(a), 0, len(b))
	return s.ops
}

func (s *myersSolver) emit(tag byte, i1, i2, j1, j2 int) {
	if i1 == i2 && j1 == j2 {
		return
	}
	if n := len(s.ops); n > 0 && s.ops[n-1].tag == tag && s.ops[n-1].i2 == i1 && s.ops[n-1].j2 == j1 {
		s.ops[n-1].i2 = i2
		s.ops[n-1].j2 = j2
		return
	}
	s.ops = append(s.ops, diffOp{tag: tag, i1: i1, i2: i2, j1: j1, j2: j2})
}

func (s *myersSolver) solve(a0, a1, b0, b1 int) {
	// Trim common prefix.
	prefix := 0
	for a0+prefix < a1 && b0+prefix < b1 && s.a[a0+prefix] == s.b[b0+prefix] {
		prefix++
	}
	if prefix > 0 {
		s.emit('e', a0, a0+prefix, b0, b0+prefix)
		a0 += prefix
		b0 += prefix
	}
	// Trim common suffix.
	suffix := 0
	for a1-suffix > a0 && b1-suffix > b0 && s.a[a1-1-suffix] == s.b[b1-1-suffix] {
		suffix++
	}
	aMidEnd, bMidEnd := a1-suffix, b1-suffix

	n, m := aMidEnd-a0, bMidEnd-b0
	switch {
	case n == 0 && m == 0:
	case n == 0:
		s.emit('i', a0, a0, b0, bMidEnd)
	case m == 0:
		s.emit('d', a0, aMidEnd, b0, b0)
	default:
		sx, sy, ex, ey, ok := s.middleSnake(a0, aMidEnd, b0, bMidEnd)
		if !ok {
			s.emit('d', a0, aMidEnd, b0, b0)
			s.emit('i', aMidEnd, aMidEnd, b0, bMidEnd)
		} else {
			s.solve(a0, a0+sx, b0, b0+sy)
			s.emit('e', a0+sx, a0+ex, b0+sy, b0+ey)
			s.solve(a0+ex, aMidEnd, b0+ey, bMidEnd)
		}
	}

	if suffix > 0 {
		s.emit('e', aMidEnd, a1, bMidEnd, b1)
	}
}

func (s *myersSolver) middleSnake(a0, a1, b0, b1 int) (sx, sy, ex, ey int, ok bool) {
	a := s.a[a0:a1]
	b := s.b[b0:b1]
	n, m := len(a), len(b)
	delta := n - m
	odd := (delta & 1) != 0
	maxD := min((n+m+1)/2, maxEditHalfSteps)
	off := maxD + 1
	vf, vr := s.vf, s.vr
	vf[off+1] = 0
	vr[off+1] = 0

	for d := 0; d <= maxD; d++ {
		// Forward search: diagonal k = x - y in [-d, d].
		for k := -d; k <= d; k += 2 {
			var x int
			if k == -d || (k != d && vf[off+k-1] < vf[off+k+1]) {
				x = vf[off+k+1]
			} else {
				x = vf[off+k-1] + 1
			}
			y := x - k
			xStart, yStart := x, y
			for x < n && y < m && a[x] == b[y] {
				x++
				y++
			}
			vf[off+k] = x
			if odd {
				c := delta - k
				if c >= -(d-1) && c <= d-1 && x+vr[off+c] >= n {
					return xStart, yStart, x, y, true
				}
			}
		}

		// Reverse search: reverse diagonal c = u - v in [-d, d],
		// where u = n - x, v = m - y, corresponding to forward diagonal k = delta - c.
		for c := -d; c <= d; c += 2 {
			var u int
			if c == -d || (c != d && vr[off+c-1] < vr[off+c+1]) {
				u = vr[off+c+1]
			} else {
				u = vr[off+c-1] + 1
			}
			v := u - c
			uStart, vStart := u, v
			for u < n && v < m && a[n-1-u] == b[m-1-v] {
				u++
				v++
			}
			vr[off+c] = u
			if !odd {
				k := delta - c
				if k >= -d && k <= d && vf[off+k]+u >= n {
					return n - u, m - v, n - uStart, m - vStart, true
				}
			}
		}
	}
	return 0, 0, 0, 0, false
}

// groupDiffOps packs raw edit operations into unified-diff hunk groups with
// ctx lines of surrounding unchanged context.
func groupDiffOps(ops []diffOp, ctx int) [][]diffOp {
	if len(ops) == 0 {
		return nil
	}
	var groups [][]diffOp
	var current []diffOp
	for idx, op := range ops {
		if op.tag != 'e' {
			current = append(current, op)
			continue
		}
		length := op.i2 - op.i1
		isFirst := idx == 0
		isLast := idx == len(ops)-1
		if isFirst && isLast {
			return nil
		}
		if isFirst {
			if length > ctx {
				op.i1 = op.i2 - ctx
				op.j1 = op.j2 - ctx
			}
			current = append(current, op)
			continue
		}
		if isLast {
			if length > ctx {
				op.i2 = op.i1 + ctx
				op.j2 = op.j1 + ctx
			}
			if len(current) > 0 {
				current = append(current, op)
				groups = append(groups, current)
				current = nil
			}
			continue
		}
		if length > 2*ctx {
			tail := diffOp{tag: 'e', i1: op.i1, i2: op.i1 + ctx, j1: op.j1, j2: op.j1 + ctx}
			current = append(current, tail)
			groups = append(groups, current)
			head := diffOp{tag: 'e', i1: op.i2 - ctx, i2: op.i2, j1: op.j2 - ctx, j2: op.j2}
			current = []diffOp{head}
		} else {
			current = append(current, op)
		}
	}
	if len(current) > 0 {
		groups = append(groups, current)
	}
	return groups
}

package automata

// Origin: Native RawGo companion incorporation aligned with github.com/ericsonweah/rawgo/primitives/lyndon
// (Jean-Pierre Duval O(N) Chen-Fox-Lyndon factorization, Kellogg Booth minimal cyclic rotation, and Z-array).

// AutomataLyndonReport summarizes Duval's O(N) Lyndon factorization, Booth's minimal rotation,
// and Gusfield's Z-array inside primitives/automata.
type AutomataLyndonReport struct {
	RuneLength                  int      `json:"rune_length"`
	Factors                     []string `json:"factors"`
	IsLyndonWord                bool     `json:"is_lyndon_word"`
	SmallestNonEmptySuffix      string   `json:"smallest_non_empty_suffix"`
	MinimalRotationOffset       int      `json:"minimal_rotation_offset"`
	CanonicalNecklace           string   `json:"canonical_necklace"`
	ZValues                     []int    `json:"z_values"`
	ChenFoxLyndonUniqueVerified bool     `json:"chen_fox_lyndon_unique_verified"`
	BoothDuvalRotationVerified  bool     `json:"booth_duval_rotation_verified"`
}

// FactorizeLyndonAndNecklace computes Jean-Pierre Duval's O(N) Chen-Fox-Lyndon factorization,
// cross-verifies Kellogg Booth's O(N) failure-function minimal cyclic rotation, and builds Gusfield's Z-array.
func FactorizeLyndonAndNecklace(text string) AutomataLyndonReport {
	r := []rune(text)
	n := len(r)
	var factors []string
	for i := 0; i < n; {
		j, k := i+1, i
		for j < n && r[k] <= r[j] {
			if r[k] < r[j] {
				k = i
			} else {
				k++
			}
			j++
		}
		step := j - k
		for i <= k {
			factors = append(factors, string(r[i:i+step]))
			i += step
		}
	}

	// Duval doubled-string minimal rotation.
	rotDuval := 0
	canon := ""
	if n > 0 {
		d := make([]rune, 2*n)
		copy(d, r)
		copy(d[n:], r)
		for i := 0; i < n; {
			rotDuval = i
			j, k := i+1, i
			for j < 2*n && d[k] <= d[j] {
				if d[k] < d[j] {
					k = i
				} else {
					k++
				}
				j++
			}
			step := j - k
			for i <= k {
				i += step
			}
		}
		canon = string(d[rotDuval : rotDuval+n])
	}

	// Booth (1980) failure-function minimal rotation.
	rotBooth := 0
	if n > 1 {
		f := make([]int, 2*n)
		for i := range f {
			f[i] = -1
		}
		k := 0
		for j := 1; j < 2*n; j++ {
			sj := r[j%n]
			i := f[j-k-1]
			for i != -1 && sj != r[(k+i+1)%n] {
				if sj < r[(k+i+1)%n] {
					k = j - i - 1
				}
				i = f[i]
			}
			if sj != r[(k+i+1)%n] {
				if sj < r[k%n] {
					k = j
				}
				f[j-k] = -1
			} else {
				f[j-k] = i + 1
			}
		}
		rotBooth = k % n
	}

	// Gusfield Z-array.
	var z []int
	if n > 0 {
		z = make([]int, n)
		z[0] = n
		left, right := 0, 0
		for i := 1; i < n; i++ {
			if i < right {
				rem := right - i
				if z[i-left] < rem {
					z[i] = z[i-left]
				} else {
					z[i] = rem
				}
			}
			for i+z[i] < n && r[z[i]] == r[i+z[i]] {
				z[i]++
			}
			if i+z[i] > right {
				left = i
				right = i + z[i]
			}
		}
	}

	cmpRunes := func(a, b []rune) int {
		m := len(a)
		if len(b) < m {
			m = len(b)
		}
		for i := 0; i < m; i++ {
			if a[i] != b[i] {
				if a[i] < b[i] {
					return -1
				}
				return 1
			}
		}
		if len(a) < len(b) {
			return -1
		}
		if len(a) > len(b) {
			return 1
		}
		return 0
	}

	cflOK := true
	var rec []rune
	for idx, f := range factors {
		fr := []rune(f)
		for suf := 1; suf < len(fr); suf++ {
			if cmpRunes(fr, fr[suf:]) >= 0 {
				cflOK = false
				break
			}
		}
		if idx > 0 && cmpRunes([]rune(factors[idx-1]), fr) < 0 {
			cflOK = false
		}
		rec = append(rec, fr...)
	}
	if string(rec) != text {
		cflOK = false
	}

	smallSuf := ""
	if len(factors) > 0 {
		smallSuf = factors[len(factors)-1]
	}

	return AutomataLyndonReport{
		RuneLength:                  n,
		Factors:                     factors,
		IsLyndonWord:                len(factors) == 1 && n > 0,
		SmallestNonEmptySuffix:      smallSuf,
		MinimalRotationOffset:       rotDuval,
		CanonicalNecklace:           canon,
		ZValues:                     z,
		ChenFoxLyndonUniqueVerified: cflOK,
		BoothDuvalRotationVerified:  rotBooth == rotDuval,
	}
}

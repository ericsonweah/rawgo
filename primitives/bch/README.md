# github.com/ericsonweah/rawgo/primitives/bch

Zero-dependency standalone Go implementation of **Bose-Chaudhuri-Hocquenghem `BCH(n, k, t)`** narrow-sense primitive binary cyclic error-correcting codes over $\mathrm{GF}(2^m)$ ($m \in \{3, 4, 5, 6, 7, 8\}$):

- **Algebraic Code Synthesis**: Constructs $\mathrm{GF}(2^m)$ via canonical primitive polynomials, partitions $\{1, 3, \dots, 2t-1\}$ into 2-cyclotomic cosets modulo $n = 2^m - 1$, builds Frobenius-invariant minimal polynomials $m_i(x) \in \mathrm{GF}(2)[x]$, and computes the exact generator $g(x) = \operatorname{lcm}(m_1(x), \dots, m_{2t-1}(x))$.
- **Systematic Polynomial Division & Syndrome Evaluation**: Encodes $k$-bit payloads systematically into cyclic multiples of $g(x)$ and evaluates $S_1, \dots, S_{2t} \in \mathrm{GF}(2^m)$.
- **Berlekamp-Massey & Chien Bounded-Distance Decoder**: Synthesizes the error-locator polynomial $\Lambda(z)$ in $O(t^2)$ operations, locates all bit-flip positions via Chien search, repairs all $\le t$-bit errors, and flags $> t$-error uncorrectable words.

# `github.com/ericsonweah/rawgo/primitives/nmf`

Zero-dependency standalone Non-Negative Matrix Factorization (`NMF`) solver implementing Lee-Seung multiplicative updates under both Euclidean Frobenius norm ($\frac{1}{2}\|V - WH\|_F^2$) and Generalized Kullback-Leibler divergence ($D_{\text{KL}}(V \| WH)$), with monotonic auxiliary-function descent and Karush-Kuhn-Tucker (`KKT`) complementary slackness verification.

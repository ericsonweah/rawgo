module github.com/ericsonweah/rawgo/examples/rawx-console

go 1.27.3

replace (
	github.com/ericsonweah/rawgo/examples/rawx-cloud => ../rawx-cloud
	github.com/ericsonweah/rawgo/examples/rawx-forge => ../rawx-forge
	github.com/ericsonweah/rawgo/mvc => ../../mvc
	github.com/ericsonweah/rawgo/primitives/aatree => ../../primitives/aatree
	github.com/ericsonweah/rawgo/primitives/absinterp => ../../primitives/absinterp
	github.com/ericsonweah/rawgo/primitives/access => ../../primitives/access
	github.com/ericsonweah/rawgo/primitives/actor => ../../primitives/actor
	github.com/ericsonweah/rawgo/primitives/admm => ../../primitives/admm
	github.com/ericsonweah/rawgo/primitives/admmconvex => ../../primitives/admmconvex
	github.com/ericsonweah/rawgo/primitives/aho => ../../primitives/aho
	github.com/ericsonweah/rawgo/primitives/ahocorasick => ../../primitives/ahocorasick
	github.com/ericsonweah/rawgo/primitives/ai => ../../primitives/ai
	github.com/ericsonweah/rawgo/primitives/aitken => ../../primitives/aitken
	github.com/ericsonweah/rawgo/primitives/analytics => ../../primitives/analytics
	github.com/ericsonweah/rawgo/primitives/analyzer => ../../primitives/analyzer
	github.com/ericsonweah/rawgo/primitives/angluin => ../../primitives/angluin
	github.com/ericsonweah/rawgo/primitives/anomaly => ../../primitives/anomaly
	github.com/ericsonweah/rawgo/primitives/apostolico => ../../primitives/apostolico
	github.com/ericsonweah/rawgo/primitives/apostolicopreparata => ../../primitives/apostolicopreparata
	github.com/ericsonweah/rawgo/primitives/arithcode => ../../primitives/arithcode
	github.com/ericsonweah/rawgo/primitives/arnoldi => ../../primitives/arnoldi
	github.com/ericsonweah/rawgo/primitives/assets => ../../primitives/assets
	github.com/ericsonweah/rawgo/primitives/astar => ../../primitives/astar
	github.com/ericsonweah/rawgo/primitives/auction => ../../primitives/auction
	github.com/ericsonweah/rawgo/primitives/aumanncep => ../../primitives/aumanncep
	github.com/ericsonweah/rawgo/primitives/auth => ../../primitives/auth
	github.com/ericsonweah/rawgo/primitives/automata => ../../primitives/automata
	github.com/ericsonweah/rawgo/primitives/avltree => ../../primitives/avltree
	github.com/ericsonweah/rawgo/primitives/baumwelch => ../../primitives/baumwelch
	github.com/ericsonweah/rawgo/primitives/bdd => ../../primitives/bdd
	github.com/ericsonweah/rawgo/primitives/bdf => ../../primitives/bdf
	github.com/ericsonweah/rawgo/primitives/belief => ../../primitives/belief
	github.com/ericsonweah/rawgo/primitives/beliefprop => ../../primitives/beliefprop
	github.com/ericsonweah/rawgo/primitives/bellmanford => ../../primitives/bellmanford
	github.com/ericsonweah/rawgo/primitives/bem => ../../primitives/bem
	github.com/ericsonweah/rawgo/primitives/benders => ../../primitives/benders
	github.com/ericsonweah/rawgo/primitives/bendersdecomp => ../../primitives/bendersdecomp
	github.com/ericsonweah/rawgo/primitives/bft => ../../primitives/bft
	github.com/ericsonweah/rawgo/primitives/bicg => ../../primitives/bicg
	github.com/ericsonweah/rawgo/primitives/bicgstab => ../../primitives/bicgstab
	github.com/ericsonweah/rawgo/primitives/biconnected => ../../primitives/biconnected
	github.com/ericsonweah/rawgo/primitives/birkhoffvon => ../../primitives/birkhoffvon
	github.com/ericsonweah/rawgo/primitives/bitap => ../../primitives/bitap
	github.com/ericsonweah/rawgo/primitives/blackwell => ../../primitives/blackwell
	github.com/ericsonweah/rawgo/primitives/blossom => ../../primitives/blossom
	github.com/ericsonweah/rawgo/primitives/bndm => ../../primitives/bndm
	github.com/ericsonweah/rawgo/primitives/boruvka => ../../primitives/boruvka
	github.com/ericsonweah/rawgo/primitives/boyermoore => ../../primitives/boyermoore
	github.com/ericsonweah/rawgo/primitives/bplustree => ../../primitives/bplustree
	github.com/ericsonweah/rawgo/primitives/branchbound => ../../primitives/branchbound
	github.com/ericsonweah/rawgo/primitives/brent => ../../primitives/brent
	github.com/ericsonweah/rawgo/primitives/broyden => ../../primitives/broyden
	github.com/ericsonweah/rawgo/primitives/bson => ../../primitives/bson
	github.com/ericsonweah/rawgo/primitives/buchi => ../../primitives/buchi
	github.com/ericsonweah/rawgo/primitives/bwt => ../../primitives/bwt
	github.com/ericsonweah/rawgo/primitives/byzquorum => ../../primitives/byzquorum
	github.com/ericsonweah/rawgo/primitives/cache => ../../primitives/cache
	github.com/ericsonweah/rawgo/primitives/cas => ../../primitives/cas
	github.com/ericsonweah/rawgo/primitives/causal => ../../primitives/causal
	github.com/ericsonweah/rawgo/primitives/cbf => ../../primitives/cbf
	github.com/ericsonweah/rawgo/primitives/cca => ../../primitives/cca
	github.com/ericsonweah/rawgo/primitives/cdc => ../../primitives/cdc
	github.com/ericsonweah/rawgo/primitives/cdcl => ../../primitives/cdcl
	github.com/ericsonweah/rawgo/primitives/cegar => ../../primitives/cegar
	github.com/ericsonweah/rawgo/primitives/cfrregret => ../../primitives/cfrregret
	github.com/ericsonweah/rawgo/primitives/cgs => ../../primitives/cgs
	github.com/ericsonweah/rawgo/primitives/changepoint => ../../primitives/changepoint
	github.com/ericsonweah/rawgo/primitives/chanhull => ../../primitives/chanhull
	github.com/ericsonweah/rawgo/primitives/chebyshev => ../../primitives/chebyshev
	github.com/ericsonweah/rawgo/primitives/cherkasskyblocking => ../../primitives/cherkasskyblocking
	github.com/ericsonweah/rawgo/primitives/cholesky => ../../primitives/cholesky
	github.com/ericsonweah/rawgo/primitives/chordal => ../../primitives/chordal
	github.com/ericsonweah/rawgo/primitives/choreography => ../../primitives/choreography
	github.com/ericsonweah/rawgo/primitives/chowliu => ../../primitives/chowliu
	github.com/ericsonweah/rawgo/primitives/christofides => ../../primitives/christofides
	github.com/ericsonweah/rawgo/primitives/chuliu => ../../primitives/chuliu
	github.com/ericsonweah/rawgo/primitives/cic => ../../primitives/cic
	github.com/ericsonweah/rawgo/primitives/cicd => ../../primitives/cicd
	github.com/ericsonweah/rawgo/primitives/clenshawcurtis => ../../primitives/clenshawcurtis
	github.com/ericsonweah/rawgo/primitives/cmaes => ../../primitives/cmaes
	github.com/ericsonweah/rawgo/primitives/cmdp => ../../primitives/cmdp
	github.com/ericsonweah/rawgo/primitives/colors => ../../primitives/colors
	github.com/ericsonweah/rawgo/primitives/colussi => ../../primitives/colussi
	github.com/ericsonweah/rawgo/primitives/compliance => ../../primitives/compliance
	github.com/ericsonweah/rawgo/primitives/concurrency => ../../primitives/concurrency
	github.com/ericsonweah/rawgo/primitives/config => ../../primitives/config
	github.com/ericsonweah/rawgo/primitives/conformal => ../../primitives/conformal
	github.com/ericsonweah/rawgo/primitives/conjugategrad => ../../primitives/conjugategrad
	github.com/ericsonweah/rawgo/primitives/conjugateresidual => ../../primitives/conjugateresidual
	github.com/ericsonweah/rawgo/primitives/console => ../../primitives/console
	github.com/ericsonweah/rawgo/primitives/control => ../../primitives/control
	github.com/ericsonweah/rawgo/primitives/convexhull => ../../primitives/convexhull
	github.com/ericsonweah/rawgo/primitives/copula => ../../primitives/copula
	github.com/ericsonweah/rawgo/primitives/corecoalition => ../../primitives/corecoalition
	github.com/ericsonweah/rawgo/primitives/crdt => ../../primitives/crdt
	github.com/ericsonweah/rawgo/primitives/crochemoreperrin => ../../primitives/crochemoreperrin
	github.com/ericsonweah/rawgo/primitives/crypto => ../../primitives/crypto
	github.com/ericsonweah/rawgo/primitives/csa => ../../primitives/csa
	github.com/ericsonweah/rawgo/primitives/css => ../../primitives/css
	github.com/ericsonweah/rawgo/primitives/cvares => ../../primitives/cvares
	github.com/ericsonweah/rawgo/primitives/cyk => ../../primitives/cyk
	github.com/ericsonweah/rawgo/primitives/dantzigwolfe => ../../primitives/dantzigwolfe
	github.com/ericsonweah/rawgo/primitives/datalog => ../../primitives/datalog
	github.com/ericsonweah/rawgo/primitives/dc3skew => ../../primitives/dc3skew
	github.com/ericsonweah/rawgo/primitives/ddl => ../../primitives/ddl
	github.com/ericsonweah/rawgo/primitives/dekkerroot => ../../primitives/dekkerroot
	github.com/ericsonweah/rawgo/primitives/delaunay => ../../primitives/delaunay
	github.com/ericsonweah/rawgo/primitives/deploy => ../../primitives/deploy
	github.com/ericsonweah/rawgo/primitives/dg => ../../primitives/dg
	github.com/ericsonweah/rawgo/primitives/dialshortest => ../../primitives/dialshortest
	github.com/ericsonweah/rawgo/primitives/dijkstra => ../../primitives/dijkstra
	github.com/ericsonweah/rawgo/primitives/dinic => ../../primitives/dinic
	github.com/ericsonweah/rawgo/primitives/dirk => ../../primitives/dirk
	github.com/ericsonweah/rawgo/primitives/discovery => ../../primitives/discovery
	github.com/ericsonweah/rawgo/primitives/disruptor => ../../primitives/disruptor
	github.com/ericsonweah/rawgo/primitives/dkg => ../../primitives/dkg
	github.com/ericsonweah/rawgo/primitives/dlx => ../../primitives/dlx
	github.com/ericsonweah/rawgo/primitives/dmd => ../../primitives/dmd
	github.com/ericsonweah/rawgo/primitives/dominator => ../../primitives/dominator
	github.com/ericsonweah/rawgo/primitives/dotenv => ../../primitives/dotenv
	github.com/ericsonweah/rawgo/primitives/dpor => ../../primitives/dpor
	github.com/ericsonweah/rawgo/primitives/driftpenalty => ../../primitives/driftpenalty
	github.com/ericsonweah/rawgo/primitives/dsp => ../../primitives/dsp
	github.com/ericsonweah/rawgo/primitives/dualaveraging => ../../primitives/dualaveraging
	github.com/ericsonweah/rawgo/primitives/earley => ../../primitives/earley
	github.com/ericsonweah/rawgo/primitives/editor => ../../primitives/editor
	github.com/ericsonweah/rawgo/primitives/edmondsblossom => ../../primitives/edmondsblossom
	github.com/ericsonweah/rawgo/primitives/edmondsbranching => ../../primitives/edmondsbranching
	github.com/ericsonweah/rawgo/primitives/edmondskarp => ../../primitives/edmondskarp
	github.com/ericsonweah/rawgo/primitives/egraph => ../../primitives/egraph
	github.com/ericsonweah/rawgo/primitives/eikonal => ../../primitives/eikonal
	github.com/ericsonweah/rawgo/primitives/ellipsoid => ../../primitives/ellipsoid
	github.com/ericsonweah/rawgo/primitives/entropy => ../../primitives/entropy
	github.com/ericsonweah/rawgo/primitives/eprocess => ../../primitives/eprocess
	github.com/ericsonweah/rawgo/primitives/erasure => ../../primitives/erasure
	github.com/ericsonweah/rawgo/primitives/ergodic => ../../primitives/ergodic
	github.com/ericsonweah/rawgo/primitives/etdrk4 => ../../primitives/etdrk4
	github.com/ericsonweah/rawgo/primitives/eulerian => ../../primitives/eulerian
	github.com/ericsonweah/rawgo/primitives/eulertourtree => ../../primitives/eulertourtree
	github.com/ericsonweah/rawgo/primitives/event => ../../primitives/event
	github.com/ericsonweah/rawgo/primitives/eventsource => ../../primitives/eventsource
	github.com/ericsonweah/rawgo/primitives/evt => ../../primitives/evt
	github.com/ericsonweah/rawgo/primitives/faker => ../../primitives/faker
	github.com/ericsonweah/rawgo/primitives/farkasdual => ../../primitives/farkasdual
	github.com/ericsonweah/rawgo/primitives/fca => ../../primitives/fca
	github.com/ericsonweah/rawgo/primitives/feature => ../../primitives/feature
	github.com/ericsonweah/rawgo/primitives/fem => ../../primitives/fem
	github.com/ericsonweah/rawgo/primitives/fhe => ../../primitives/fhe
	github.com/ericsonweah/rawgo/primitives/filonquad => ../../primitives/filonquad
	github.com/ericsonweah/rawgo/primitives/fista => ../../primitives/fista
	github.com/ericsonweah/rawgo/primitives/floydcycle => ../../primitives/floydcycle
	github.com/ericsonweah/rawgo/primitives/floydwarshall => ../../primitives/floydwarshall
	github.com/ericsonweah/rawgo/primitives/fmindex => ../../primitives/fmindex
	github.com/ericsonweah/rawgo/primitives/fordfulkerson => ../../primitives/fordfulkerson
	github.com/ericsonweah/rawgo/primitives/fordsidi => ../../primitives/fordsidi
	github.com/ericsonweah/rawgo/primitives/formula => ../../primitives/formula
	github.com/ericsonweah/rawgo/primitives/fountain => ../../primitives/fountain
	github.com/ericsonweah/rawgo/primitives/fraenkelsquares => ../../primitives/fraenkelsquares
	github.com/ericsonweah/rawgo/primitives/frankwolfe => ../../primitives/frankwolfe
	github.com/ericsonweah/rawgo/primitives/frankwolfelp => ../../primitives/frankwolfelp
	github.com/ericsonweah/rawgo/primitives/fst => ../../primitives/fst
	github.com/ericsonweah/rawgo/primitives/fvm => ../../primitives/fvm
	github.com/ericsonweah/rawgo/primitives/gabowscc => ../../primitives/gabowscc
	github.com/ericsonweah/rawgo/primitives/galeshapley => ../../primitives/galeshapley
	github.com/ericsonweah/rawgo/primitives/galilgiancarlo => ../../primitives/galilgiancarlo
	github.com/ericsonweah/rawgo/primitives/galilseiferas => ../../primitives/galilseiferas
	github.com/ericsonweah/rawgo/primitives/gametheory => ../../primitives/gametheory
	github.com/ericsonweah/rawgo/primitives/garbled => ../../primitives/garbled
	github.com/ericsonweah/rawgo/primitives/gausschebyshev => ../../primitives/gausschebyshev
	github.com/ericsonweah/rawgo/primitives/gausshermite => ../../primitives/gausshermite
	github.com/ericsonweah/rawgo/primitives/gaussjacobi => ../../primitives/gaussjacobi
	github.com/ericsonweah/rawgo/primitives/gausskronrod => ../../primitives/gausskronrod
	github.com/ericsonweah/rawgo/primitives/gausslaguerre => ../../primitives/gausslaguerre
	github.com/ericsonweah/rawgo/primitives/gausslobatto => ../../primitives/gausslobatto
	github.com/ericsonweah/rawgo/primitives/gaussradau => ../../primitives/gaussradau
	github.com/ericsonweah/rawgo/primitives/gcr => ../../primitives/gcr
	github.com/ericsonweah/rawgo/primitives/geo => ../../primitives/geo
	github.com/ericsonweah/rawgo/primitives/geodb => ../../primitives/geodb
	github.com/ericsonweah/rawgo/primitives/gittinsindex => ../../primitives/gittinsindex
	github.com/ericsonweah/rawgo/primitives/glushkov => ../../primitives/glushkov
	github.com/ericsonweah/rawgo/primitives/gmres => ../../primitives/gmres
	github.com/ericsonweah/rawgo/primitives/goldensection => ../../primitives/goldensection
	github.com/ericsonweah/rawgo/primitives/gomory => ../../primitives/gomory
	github.com/ericsonweah/rawgo/primitives/gomorycut => ../../primitives/gomorycut
	github.com/ericsonweah/rawgo/primitives/gomoryhu => ../../primitives/gomoryhu
	github.com/ericsonweah/rawgo/primitives/gossip => ../../primitives/gossip
	github.com/ericsonweah/rawgo/primitives/gp => ../../primitives/gp
	github.com/ericsonweah/rawgo/primitives/graggbulirsch => ../../primitives/graggbulirsch
	github.com/ericsonweah/rawgo/primitives/grahamscan => ../../primitives/grahamscan
	github.com/ericsonweah/rawgo/primitives/graph => ../../primitives/graph
	github.com/ericsonweah/rawgo/primitives/graphql => ../../primitives/graphql
	github.com/ericsonweah/rawgo/primitives/grobner => ../../primitives/grobner
	github.com/ericsonweah/rawgo/primitives/halleyroot => ../../primitives/halleyroot
	github.com/ericsonweah/rawgo/primitives/hash => ../../primitives/hash
	github.com/ericsonweah/rawgo/primitives/hawkesproc => ../../primitives/hawkesproc
	github.com/ericsonweah/rawgo/primitives/heavyedgepath => ../../primitives/heavyedgepath
	github.com/ericsonweah/rawgo/primitives/helpers => ../../primitives/helpers
	github.com/ericsonweah/rawgo/primitives/highlight => ../../primitives/highlight
	github.com/ericsonweah/rawgo/primitives/hinfinity => ../../primitives/hinfinity
	github.com/ericsonweah/rawgo/primitives/hjireach => ../../primitives/hjireach
	github.com/ericsonweah/rawgo/primitives/hopcroft => ../../primitives/hopcroft
	github.com/ericsonweah/rawgo/primitives/hopcroftkarp => ../../primitives/hopcroftkarp
	github.com/ericsonweah/rawgo/primitives/horspool => ../../primitives/horspool
	github.com/ericsonweah/rawgo/primitives/hott => ../../primitives/hott
	github.com/ericsonweah/rawgo/primitives/html => ../../primitives/html
	github.com/ericsonweah/rawgo/primitives/http => ../../primitives/http
	github.com/ericsonweah/rawgo/primitives/hungarian => ../../primitives/hungarian
	github.com/ericsonweah/rawgo/primitives/hypergraph => ../../primitives/hypergraph
	github.com/ericsonweah/rawgo/primitives/hyperprop => ../../primitives/hyperprop
	github.com/ericsonweah/rawgo/primitives/i18n => ../../primitives/i18n
	github.com/ericsonweah/rawgo/primitives/iam => ../../primitives/iam
	github.com/ericsonweah/rawgo/primitives/ica => ../../primitives/ica
	github.com/ericsonweah/rawgo/primitives/idrs => ../../primitives/idrs
	github.com/ericsonweah/rawgo/primitives/illinoisroot => ../../primitives/illinoisroot
	github.com/ericsonweah/rawgo/primitives/image => ../../primitives/image
	github.com/ericsonweah/rawgo/primitives/imex => ../../primitives/imex
	github.com/ericsonweah/rawgo/primitives/inducedsa => ../../primitives/inducedsa
	github.com/ericsonweah/rawgo/primitives/infogeo => ../../primitives/infogeo
	github.com/ericsonweah/rawgo/primitives/intervalode => ../../primitives/intervalode
	github.com/ericsonweah/rawgo/primitives/ipa => ../../primitives/ipa
	github.com/ericsonweah/rawgo/primitives/isotonicreg => ../../primitives/isotonicreg
	github.com/ericsonweah/rawgo/primitives/jarvismarch => ../../primitives/jarvismarch
	github.com/ericsonweah/rawgo/primitives/johnson => ../../primitives/johnson
	github.com/ericsonweah/rawgo/primitives/johnsonsapsp => ../../primitives/johnsonsapsp
	github.com/ericsonweah/rawgo/primitives/journal => ../../primitives/journal
	github.com/ericsonweah/rawgo/primitives/js => ../../primitives/js
	github.com/ericsonweah/rawgo/primitives/jwt => ../../primitives/jwt
	github.com/ericsonweah/rawgo/primitives/kaczmarz => ../../primitives/kaczmarz
	github.com/ericsonweah/rawgo/primitives/kalmansmooth => ../../primitives/kalmansmooth
	github.com/ericsonweah/rawgo/primitives/kalmanukf => ../../primitives/kalmanukf
	github.com/ericsonweah/rawgo/primitives/karger => ../../primitives/karger
	github.com/ericsonweah/rawgo/primitives/kargermincut => ../../primitives/kargermincut
	github.com/ericsonweah/rawgo/primitives/karkkainensanders => ../../primitives/karkkainensanders
	github.com/ericsonweah/rawgo/primitives/karmarkar => ../../primitives/karmarkar
	github.com/ericsonweah/rawgo/primitives/karppratt => ../../primitives/karppratt
	github.com/ericsonweah/rawgo/primitives/kasai => ../../primitives/kasai
	github.com/ericsonweah/rawgo/primitives/kat => ../../primitives/kat
	github.com/ericsonweah/rawgo/primitives/kellycriterion => ../../primitives/kellycriterion
	github.com/ericsonweah/rawgo/primitives/kirkpatrickseidel => ../../primitives/kirkpatrickseidel
	github.com/ericsonweah/rawgo/primitives/kmp => ../../primitives/kmp
	github.com/ericsonweah/rawgo/primitives/knuthbendix => ../../primitives/knuthbendix
	github.com/ericsonweah/rawgo/primitives/kolmogorov => ../../primitives/kolmogorov
	github.com/ericsonweah/rawgo/primitives/koopman => ../../primitives/koopman
	github.com/ericsonweah/rawgo/primitives/kosarajuscc => ../../primitives/kosarajuscc
	github.com/ericsonweah/rawgo/primitives/kripke => ../../primitives/kripke
	github.com/ericsonweah/rawgo/primitives/kruskal => ../../primitives/kruskal
	github.com/ericsonweah/rawgo/primitives/kubicaruns => ../../primitives/kubicaruns
	github.com/ericsonweah/rawgo/primitives/kuhnmunkres => ../../primitives/kuhnmunkres
	github.com/ericsonweah/rawgo/primitives/lagrangiandual => ../../primitives/lagrangiandual
	github.com/ericsonweah/rawgo/primitives/lanczos => ../../primitives/lanczos
	github.com/ericsonweah/rawgo/primitives/larssonsadakane => ../../primitives/larssonsadakane
	github.com/ericsonweah/rawgo/primitives/lattice => ../../primitives/lattice
	github.com/ericsonweah/rawgo/primitives/lbfgs => ../../primitives/lbfgs
	github.com/ericsonweah/rawgo/primitives/lbm => ../../primitives/lbm
	github.com/ericsonweah/rawgo/primitives/ldpc => ../../primitives/ldpc
	github.com/ericsonweah/rawgo/primitives/ledger => ../../primitives/ledger
	github.com/ericsonweah/rawgo/primitives/levinson => ../../primitives/levinson
	github.com/ericsonweah/rawgo/primitives/linearlogic => ../../primitives/linearlogic
	github.com/ericsonweah/rawgo/primitives/linkcuttree => ../../primitives/linkcuttree
	github.com/ericsonweah/rawgo/primitives/live => ../../primitives/live
	github.com/ericsonweah/rawgo/primitives/lobpcg => ../../primitives/lobpcg
	github.com/ericsonweah/rawgo/primitives/logger => ../../primitives/logger
	github.com/ericsonweah/rawgo/primitives/lr1 => ../../primitives/lr1
	github.com/ericsonweah/rawgo/primitives/lsm => ../../primitives/lsm
	github.com/ericsonweah/rawgo/primitives/lsmr => ../../primitives/lsmr
	github.com/ericsonweah/rawgo/primitives/lsqr => ../../primitives/lsqr
	github.com/ericsonweah/rawgo/primitives/lyapunov => ../../primitives/lyapunov
	github.com/ericsonweah/rawgo/primitives/lyndon => ../../primitives/lyndon
	github.com/ericsonweah/rawgo/primitives/lz77 => ../../primitives/lz77
	github.com/ericsonweah/rawgo/primitives/mail => ../../primitives/mail
	github.com/ericsonweah/rawgo/primitives/manacher => ../../primitives/manacher
	github.com/ericsonweah/rawgo/primitives/manbermyers => ../../primitives/manbermyers
	github.com/ericsonweah/rawgo/primitives/matching => ../../primitives/matching
	github.com/ericsonweah/rawgo/primitives/matrixprofile => ../../primitives/matrixprofile
	github.com/ericsonweah/rawgo/primitives/matroid => ../../primitives/matroid
	github.com/ericsonweah/rawgo/primitives/maxplus => ../../primitives/maxplus
	github.com/ericsonweah/rawgo/primitives/mcts => ../../primitives/mcts
	github.com/ericsonweah/rawgo/primitives/meanfield => ../../primitives/meanfield
	github.com/ericsonweah/rawgo/primitives/meanpayoff => ../../primitives/meanpayoff
	github.com/ericsonweah/rawgo/primitives/mechanism => ../../primitives/mechanism
	github.com/ericsonweah/rawgo/primitives/mehrotra => ../../primitives/mehrotra
	github.com/ericsonweah/rawgo/primitives/merkle => ../../primitives/merkle
	github.com/ericsonweah/rawgo/primitives/mesh => ../../primitives/mesh
	github.com/ericsonweah/rawgo/primitives/microservice => ../../primitives/microservice
	github.com/ericsonweah/rawgo/primitives/mime => ../../primitives/mime
	github.com/ericsonweah/rawgo/primitives/mincostflow => ../../primitives/mincostflow
	github.com/ericsonweah/rawgo/primitives/minres => ../../primitives/minres
	github.com/ericsonweah/rawgo/primitives/mirrorprox => ../../primitives/mirrorprox
	github.com/ericsonweah/rawgo/primitives/monitor => ../../primitives/monitor
	github.com/ericsonweah/rawgo/primitives/monotonechain => ../../primitives/monotonechain
	github.com/ericsonweah/rawgo/primitives/mpc => ../../primitives/mpc
	github.com/ericsonweah/rawgo/primitives/mtl => ../../primitives/mtl
	github.com/ericsonweah/rawgo/primitives/mullerroot => ../../primitives/mullerroot
	github.com/ericsonweah/rawgo/primitives/multigrid => ../../primitives/multigrid
	github.com/ericsonweah/rawgo/primitives/myersdiff => ../../primitives/myersdiff
	github.com/ericsonweah/rawgo/primitives/neldermead => ../../primitives/neldermead
	github.com/ericsonweah/rawgo/primitives/netcalc => ../../primitives/netcalc
	github.com/ericsonweah/rawgo/primitives/networksimplex => ../../primitives/networksimplex
	github.com/ericsonweah/rawgo/primitives/nexosjs => ../../primitives/nexosjs
	github.com/ericsonweah/rawgo/primitives/nmf => ../../primitives/nmf
	github.com/ericsonweah/rawgo/primitives/notify => ../../primitives/notify
	github.com/ericsonweah/rawgo/primitives/ntt => ../../primitives/ntt
	github.com/ericsonweah/rawgo/primitives/nystrom => ../../primitives/nystrom
	github.com/ericsonweah/rawgo/primitives/observe => ../../primitives/observe
	github.com/ericsonweah/rawgo/primitives/ode => ../../primitives/ode
	github.com/ericsonweah/rawgo/primitives/olap => ../../primitives/olap
	github.com/ericsonweah/rawgo/primitives/opt => ../../primitives/opt
	github.com/ericsonweah/rawgo/primitives/oram => ../../primitives/oram
	github.com/ericsonweah/rawgo/primitives/orderbook => ../../primitives/orderbook
	github.com/ericsonweah/rawgo/primitives/orlinlinmincost => ../../primitives/orlinlinmincost
	github.com/ericsonweah/rawgo/primitives/orlinscaling => ../../primitives/orlinscaling
	github.com/ericsonweah/rawgo/primitives/ot => ../../primitives/ot
	github.com/ericsonweah/rawgo/primitives/pade => ../../primitives/pade
	github.com/ericsonweah/rawgo/primitives/pagerank => ../../primitives/pagerank
	github.com/ericsonweah/rawgo/primitives/pareto => ../../primitives/pareto
	github.com/ericsonweah/rawgo/primitives/paritygame => ../../primitives/paritygame
	github.com/ericsonweah/rawgo/primitives/parquet => ../../primitives/parquet
	github.com/ericsonweah/rawgo/primitives/particlefilter => ../../primitives/particlefilter
	github.com/ericsonweah/rawgo/primitives/patriciatrie => ../../primitives/patriciatrie
	github.com/ericsonweah/rawgo/primitives/payment => ../../primitives/payment
	github.com/ericsonweah/rawgo/primitives/pdf => ../../primitives/pdf
	github.com/ericsonweah/rawgo/primitives/pdr => ../../primitives/pdr
	github.com/ericsonweah/rawgo/primitives/pegger => ../../primitives/pegger
	github.com/ericsonweah/rawgo/primitives/petri => ../../primitives/petri
	github.com/ericsonweah/rawgo/primitives/pgm => ../../primitives/pgm
	github.com/ericsonweah/rawgo/primitives/phone => ../../primitives/phone
	github.com/ericsonweah/rawgo/primitives/planarity => ../../primitives/planarity
	github.com/ericsonweah/rawgo/primitives/pm => ../../primitives/pm
	github.com/ericsonweah/rawgo/primitives/polar => ../../primitives/polar
	github.com/ericsonweah/rawgo/primitives/policy => ../../primitives/policy
	github.com/ericsonweah/rawgo/primitives/pomdp => ../../primitives/pomdp
	github.com/ericsonweah/rawgo/primitives/pontryagin => ../../primitives/pontryagin
	github.com/ericsonweah/rawgo/primitives/pqc => ../../primitives/pqc
	github.com/ericsonweah/rawgo/primitives/prim => ../../primitives/prim
	github.com/ericsonweah/rawgo/primitives/prismmdp => ../../primitives/prismmdp
	github.com/ericsonweah/rawgo/primitives/privacy => ../../primitives/privacy
	github.com/ericsonweah/rawgo/primitives/processmine => ../../primitives/processmine
	github.com/ericsonweah/rawgo/primitives/provenance => ../../primitives/provenance
	github.com/ericsonweah/rawgo/primitives/proximalgrad => ../../primitives/proximalgrad
	github.com/ericsonweah/rawgo/primitives/proxy => ../../primitives/proxy
	github.com/ericsonweah/rawgo/primitives/push => ../../primitives/push
	github.com/ericsonweah/rawgo/primitives/pushrelabel => ../../primitives/pushrelabel
	github.com/ericsonweah/rawgo/primitives/pwa => ../../primitives/pwa
	github.com/ericsonweah/rawgo/primitives/qmr => ../../primitives/qmr
	github.com/ericsonweah/rawgo/primitives/qrhouseholder => ../../primitives/qrhouseholder
	github.com/ericsonweah/rawgo/primitives/quantum => ../../primitives/quantum
	github.com/ericsonweah/rawgo/primitives/queue => ../../primitives/queue
	github.com/ericsonweah/rawgo/primitives/queueing => ../../primitives/queueing
	github.com/ericsonweah/rawgo/primitives/quic => ../../primitives/quic
	github.com/ericsonweah/rawgo/primitives/quickhull => ../../primitives/quickhull
	github.com/ericsonweah/rawgo/primitives/rabinkarp => ../../primitives/rabinkarp
	github.com/ericsonweah/rawgo/primitives/radau => ../../primitives/radau
	github.com/ericsonweah/rawgo/primitives/raft => ../../primitives/raft
	github.com/ericsonweah/rawgo/primitives/ramadge => ../../primitives/ramadge
	github.com/ericsonweah/rawgo/primitives/rawmongo => ../../primitives/rawmongo
	github.com/ericsonweah/rawgo/primitives/realtime => ../../primitives/realtime
	github.com/ericsonweah/rawgo/primitives/reconcile => ../../primitives/reconcile
	github.com/ericsonweah/rawgo/primitives/redblack => ../../primitives/redblack
	github.com/ericsonweah/rawgo/primitives/redis => ../../primitives/redis
	github.com/ericsonweah/rawgo/primitives/reedsolomon => ../../primitives/reedsolomon
	github.com/ericsonweah/rawgo/primitives/relalg => ../../primitives/relalg
	github.com/ericsonweah/rawgo/primitives/relyguarantee => ../../primitives/relyguarantee
	github.com/ericsonweah/rawgo/primitives/repair => ../../primitives/repair
	github.com/ericsonweah/rawgo/primitives/resilience => ../../primitives/resilience
	github.com/ericsonweah/rawgo/primitives/reversefactor => ../../primitives/reversefactor
	github.com/ericsonweah/rawgo/primitives/rhmpc => ../../primitives/rhmpc
	github.com/ericsonweah/rawgo/primitives/riccati => ../../primitives/riccati
	github.com/ericsonweah/rawgo/primitives/ridderroot => ../../primitives/ridderroot
	github.com/ericsonweah/rawgo/primitives/rk45 => ../../primitives/rk45
	github.com/ericsonweah/rawgo/primitives/rkc => ../../primitives/rkc
	github.com/ericsonweah/rawgo/primitives/roaring => ../../primitives/roaring
	github.com/ericsonweah/rawgo/primitives/romberg => ../../primitives/romberg
	github.com/ericsonweah/rawgo/primitives/rosenbrock => ../../primitives/rosenbrock
	github.com/ericsonweah/rawgo/primitives/roughpath => ../../primitives/roughpath
	github.com/ericsonweah/rawgo/primitives/router => ../../primitives/router
	github.com/ericsonweah/rawgo/primitives/rpc => ../../primitives/rpc
	github.com/ericsonweah/rawgo/primitives/rpca => ../../primitives/rpca
	github.com/ericsonweah/rawgo/primitives/sais => ../../primitives/sais
	github.com/ericsonweah/rawgo/primitives/sbom => ../../primitives/sbom
	github.com/ericsonweah/rawgo/primitives/scapegoattree => ../../primitives/scapegoattree
	github.com/ericsonweah/rawgo/primitives/scheduler => ../../primitives/scheduler
	github.com/ericsonweah/rawgo/primitives/schemareg => ../../primitives/schemareg
	github.com/ericsonweah/rawgo/primitives/sde => ../../primitives/sde
	github.com/ericsonweah/rawgo/primitives/sdfdataflow => ../../primitives/sdfdataflow
	github.com/ericsonweah/rawgo/primitives/sdp => ../../primitives/sdp
	github.com/ericsonweah/rawgo/primitives/sdspa => ../../primitives/sdspa
	github.com/ericsonweah/rawgo/primitives/search => ../../primitives/search
	github.com/ericsonweah/rawgo/primitives/security => ../../primitives/security
	github.com/ericsonweah/rawgo/primitives/seplogic => ../../primitives/seplogic
	github.com/ericsonweah/rawgo/primitives/servicemesh => ../../primitives/servicemesh
	github.com/ericsonweah/rawgo/primitives/session => ../../primitives/session
	github.com/ericsonweah/rawgo/primitives/sessiontype => ../../primitives/sessiontype
	github.com/ericsonweah/rawgo/primitives/shapley => ../../primitives/shapley
	github.com/ericsonweah/rawgo/primitives/sharding => ../../primitives/sharding
	github.com/ericsonweah/rawgo/primitives/sheaf => ../../primitives/sheaf
	github.com/ericsonweah/rawgo/primitives/shiftor => ../../primitives/shiftor
	github.com/ericsonweah/rawgo/primitives/shubertpiyavskii => ../../primitives/shubertpiyavskii
	github.com/ericsonweah/rawgo/primitives/sim => ../../primitives/sim
	github.com/ericsonweah/rawgo/primitives/simonautomaton => ../../primitives/simonautomaton
	github.com/ericsonweah/rawgo/primitives/simonstrings => ../../primitives/simonstrings
	github.com/ericsonweah/rawgo/primitives/simplex => ../../primitives/simplex
	github.com/ericsonweah/rawgo/primitives/simpsonquad => ../../primitives/simpsonquad
	github.com/ericsonweah/rawgo/primitives/sinkhorn => ../../primitives/sinkhorn
	github.com/ericsonweah/rawgo/primitives/sinkhornbary => ../../primitives/sinkhornbary
	github.com/ericsonweah/rawgo/primitives/sinkhornknopp => ../../primitives/sinkhornknopp
	github.com/ericsonweah/rawgo/primitives/sketch => ../../primitives/sketch
	github.com/ericsonweah/rawgo/primitives/skiplist => ../../primitives/skiplist
	github.com/ericsonweah/rawgo/primitives/smt => ../../primitives/smt
	github.com/ericsonweah/rawgo/primitives/sncbounds => ../../primitives/sncbounds
	github.com/ericsonweah/rawgo/primitives/solver => ../../primitives/solver
	github.com/ericsonweah/rawgo/primitives/sosprog => ../../primitives/sosprog
	github.com/ericsonweah/rawgo/primitives/spatial => ../../primitives/spatial
	github.com/ericsonweah/rawgo/primitives/spectral => ../../primitives/spectral
	github.com/ericsonweah/rawgo/primitives/spfa => ../../primitives/spfa
	github.com/ericsonweah/rawgo/primitives/sph => ../../primitives/sph
	github.com/ericsonweah/rawgo/primitives/splaytree => ../../primitives/splaytree
	github.com/ericsonweah/rawgo/primitives/sql => ../../primitives/sql
	github.com/ericsonweah/rawgo/primitives/sqp => ../../primitives/sqp
	github.com/ericsonweah/rawgo/primitives/steffensen => ../../primitives/steffensen
	github.com/ericsonweah/rawgo/primitives/steinvariational => ../../primitives/steinvariational
	github.com/ericsonweah/rawgo/primitives/stlrobust => ../../primitives/stlrobust
	github.com/ericsonweah/rawgo/primitives/stm => ../../primitives/stm
	github.com/ericsonweah/rawgo/primitives/stoerneville => ../../primitives/stoerneville
	github.com/ericsonweah/rawgo/primitives/stoerwagner => ../../primitives/stoerwagner
	github.com/ericsonweah/rawgo/primitives/storage => ../../primitives/storage
	github.com/ericsonweah/rawgo/primitives/store => ../../primitives/store
	github.com/ericsonweah/rawgo/primitives/stream => ../../primitives/stream
	github.com/ericsonweah/rawgo/primitives/subgradient => ../../primitives/subgradient
	github.com/ericsonweah/rawgo/primitives/submodular => ../../primitives/submodular
	github.com/ericsonweah/rawgo/primitives/succinct => ../../primitives/succinct
	github.com/ericsonweah/rawgo/primitives/suffixautomaton => ../../primitives/suffixautomaton
	github.com/ericsonweah/rawgo/primitives/sundaysearch => ../../primitives/sundaysearch
	github.com/ericsonweah/rawgo/primitives/support => ../../primitives/support
	github.com/ericsonweah/rawgo/primitives/suurballe => ../../primitives/suurballe
	github.com/ericsonweah/rawgo/primitives/symmlq => ../../primitives/symmlq
	github.com/ericsonweah/rawgo/primitives/symplectic => ../../primitives/symplectic
	github.com/ericsonweah/rawgo/primitives/tanhsinh => ../../primitives/tanhsinh
	github.com/ericsonweah/rawgo/primitives/tarjan => ../../primitives/tarjan
	github.com/ericsonweah/rawgo/primitives/tarjanbridge => ../../primitives/tarjanbridge
	github.com/ericsonweah/rawgo/primitives/tarjanlca => ../../primitives/tarjanlca
	github.com/ericsonweah/rawgo/primitives/tarjanscc => ../../primitives/tarjanscc
	github.com/ericsonweah/rawgo/primitives/tarjanvishkin => ../../primitives/tarjanvishkin
	github.com/ericsonweah/rawgo/primitives/tcp => ../../primitives/tcp
	github.com/ericsonweah/rawgo/primitives/tda => ../../primitives/tda
	github.com/ericsonweah/rawgo/primitives/telemetry => ../../primitives/telemetry
	github.com/ericsonweah/rawgo/primitives/tensor => ../../primitives/tensor
	github.com/ericsonweah/rawgo/primitives/test => ../../primitives/test
	github.com/ericsonweah/rawgo/primitives/tfqmr => ../../primitives/tfqmr
	github.com/ericsonweah/rawgo/primitives/thompsonsamp => ../../primitives/thompsonsamp
	github.com/ericsonweah/rawgo/primitives/timedauto => ../../primitives/timedauto
	github.com/ericsonweah/rawgo/primitives/treap => ../../primitives/treap
	github.com/ericsonweah/rawgo/primitives/treewidth => ../../primitives/treewidth
	github.com/ericsonweah/rawgo/primitives/tropical => ../../primitives/tropical
	github.com/ericsonweah/rawgo/primitives/trustregion => ../../primitives/trustregion
	github.com/ericsonweah/rawgo/primitives/tsdb => ../../primitives/tsdb
	github.com/ericsonweah/rawgo/primitives/tucker => ../../primitives/tucker
	github.com/ericsonweah/rawgo/primitives/tutte => ../../primitives/tutte
	github.com/ericsonweah/rawgo/primitives/twopc => ../../primitives/twopc
	github.com/ericsonweah/rawgo/primitives/twoway => ../../primitives/twoway
	github.com/ericsonweah/rawgo/primitives/udp => ../../primitives/udp
	github.com/ericsonweah/rawgo/primitives/ukkonen => ../../primitives/ukkonen
	github.com/ericsonweah/rawgo/primitives/ukkonenlcp => ../../primitives/ukkonenlcp
	github.com/ericsonweah/rawgo/primitives/unified => ../../primitives/unified
	github.com/ericsonweah/rawgo/primitives/validation => ../../primitives/validation
	github.com/ericsonweah/rawgo/primitives/vass => ../../primitives/vass
	github.com/ericsonweah/rawgo/primitives/vault => ../../primitives/vault
	github.com/ericsonweah/rawgo/primitives/vcgmech => ../../primitives/vcgmech
	github.com/ericsonweah/rawgo/primitives/vcs => ../../primitives/vcs
	github.com/ericsonweah/rawgo/primitives/vector => ../../primitives/vector
	github.com/ericsonweah/rawgo/primitives/vf2 => ../../primitives/vf2
	github.com/ericsonweah/rawgo/primitives/view => ../../primitives/view
	github.com/ericsonweah/rawgo/primitives/viterbihmm => ../../primitives/viterbihmm
	github.com/ericsonweah/rawgo/primitives/voronoi => ../../primitives/voronoi
	github.com/ericsonweah/rawgo/primitives/vortex => ../../primitives/vortex
	github.com/ericsonweah/rawgo/primitives/waf => ../../primitives/waf
	github.com/ericsonweah/rawgo/primitives/waldsequential => ../../primitives/waldsequential
	github.com/ericsonweah/rawgo/primitives/wasi => ../../primitives/wasi
	github.com/ericsonweah/rawgo/primitives/wasm => ../../primitives/wasm
	github.com/ericsonweah/rawgo/primitives/wassersteindro => ../../primitives/wassersteindro
	github.com/ericsonweah/rawgo/primitives/waveeq => ../../primitives/waveeq
	github.com/ericsonweah/rawgo/primitives/wavelet => ../../primitives/wavelet
	github.com/ericsonweah/rawgo/primitives/waveletrg => ../../primitives/waveletrg
	github.com/ericsonweah/rawgo/primitives/wbtree => ../../primitives/wbtree
	github.com/ericsonweah/rawgo/primitives/webrtc => ../../primitives/webrtc
	github.com/ericsonweah/rawgo/primitives/weno => ../../primitives/weno
	github.com/ericsonweah/rawgo/primitives/wire => ../../primitives/wire
	github.com/ericsonweah/rawgo/primitives/workflow => ../../primitives/workflow
	github.com/ericsonweah/rawgo/primitives/ws => ../../primitives/ws
	github.com/ericsonweah/rawgo/primitives/yen => ../../primitives/yen
	github.com/ericsonweah/rawgo/primitives/zalgorithm => ../../primitives/zalgorithm
	github.com/ericsonweah/rawgo/primitives/zkp => ../../primitives/zkp
	github.com/ericsonweah/rawgo/primitives/zonotope => ../../primitives/zonotope
)

replace github.com/ericsonweah/rawgo/primitives/bridge => ../../primitives/bridge

replace github.com/ericsonweah/rawgo/primitives/acme => ../../primitives/acme

replace github.com/ericsonweah/rawgo/primitives/lsp => ../../primitives/lsp

replace github.com/ericsonweah/rawgo/primitives/mcp => ../../primitives/mcp

replace github.com/ericsonweah/rawgo/primitives/sqlite => ../../primitives/sqlite

replace github.com/ericsonweah/rawgo/primitives/bronkerbosch => ../../primitives/bronkerbosch

replace github.com/ericsonweah/rawgo/primitives/pdhg => ../../primitives/pdhg

replace github.com/ericsonweah/rawgo/primitives/bch => ../../primitives/bch

replace github.com/ericsonweah/rawgo/primitives/fmm => ../../primitives/fmm

replace github.com/ericsonweah/rawgo/primitives/sylvester => ../../primitives/sylvester

replace github.com/ericsonweah/rawgo/primitives/gentzen => ../../primitives/gentzen

replace github.com/ericsonweah/rawgo/primitives/gaussquad => ../../primitives/gaussquad

replace github.com/ericsonweah/rawgo/primitives/parareal => ../../primitives/parareal

replace github.com/ericsonweah/rawgo/primitives/admin => ../../primitives/admin

replace github.com/ericsonweah/rawgo/primitives/duval => ../../primitives/duval

replace github.com/ericsonweah/rawgo/primitives/fejer => ../../primitives/fejer

replace github.com/ericsonweah/rawgo/primitives/nagamochi => ../../primitives/nagamochi

replace github.com/ericsonweah/rawgo/primitives/turbobm => ../../primitives/turbobm

replace github.com/ericsonweah/rawgo/primitives/barycentric => ../../primitives/barycentric

replace github.com/ericsonweah/rawgo/primitives/haoorlin => ../../primitives/haoorlin

replace github.com/ericsonweah/rawgo/primitives/mainlorentz => ../../primitives/mainlorentz

replace github.com/ericsonweah/rawgo/primitives/newtoncotes => ../../primitives/newtoncotes

replace github.com/ericsonweah/rawgo/primitives/raita => ../../primitives/raita

replace github.com/ericsonweah/rawgo/primitives/smithsearch => ../../primitives/smithsearch

replace github.com/ericsonweah/rawgo/primitives/kargerstein => ../../primitives/kargerstein

replace github.com/ericsonweah/rawgo/primitives/crochemore => ../../primitives/crochemore

replace github.com/ericsonweah/rawgo/primitives/remez => ../../primitives/remez

replace github.com/ericsonweah/rawgo/primitives/berryravindran => ../../primitives/berryravindran

replace github.com/ericsonweah/rawgo/primitives/gusfield => ../../primitives/gusfield

replace github.com/ericsonweah/rawgo/primitives/kolpakovkucherov => ../../primitives/kolpakovkucherov

replace github.com/ericsonweah/rawgo/primitives/floaterhormann => ../../primitives/floaterhormann

replace github.com/ericsonweah/rawgo/primitives/zhutakaoka => ../../primitives/zhutakaoka

replace github.com/ericsonweah/rawgo/primitives/goldbergtarjan => ../../primitives/goldbergtarjan

replace github.com/ericsonweah/rawgo/primitives/bannai => ../../primitives/bannai

replace github.com/ericsonweah/rawgo/primitives/aaa => ../../primitives/aaa

replace github.com/ericsonweah/rawgo/primitives/fjs => ../../primitives/fjs

replace github.com/ericsonweah/rawgo/primitives/nagamochiibaraki => ../../primitives/nagamochiibaraki

replace github.com/ericsonweah/rawgo/primitives/booth => ../../primitives/booth

replace github.com/ericsonweah/rawgo/primitives/thiele => ../../primitives/thiele

replace github.com/ericsonweah/rawgo/primitives/reversecolussi => ../../primitives/reversecolussi

replace github.com/ericsonweah/rawgo/primitives/matula => ../../primitives/matula

replace github.com/ericsonweah/rawgo/primitives/shiloachvishkin => ../../primitives/shiloachvishkin

replace github.com/ericsonweah/rawgo/primitives/bulirschstoer => ../../primitives/bulirschstoer

replace github.com/ericsonweah/rawgo/primitives/tunedbm => ../../primitives/tunedbm

replace github.com/ericsonweah/rawgo/primitives/gabowmincut => ../../primitives/gabowmincut

replace github.com/ericsonweah/rawgo/primitives/jeuring => ../../primitives/jeuring

replace github.com/ericsonweah/rawgo/primitives/wynnepsilon => ../../primitives/wynnepsilon

replace github.com/ericsonweah/rawgo/primitives/apostolicogiancarlo => ../../primitives/apostolicogiancarlo

replace github.com/ericsonweah/rawgo/primitives/padbergrao => ../../primitives/padbergrao

replace github.com/ericsonweah/rawgo/primitives/karpmillerrosenberg => ../../primitives/karpmillerrosenberg

replace github.com/ericsonweah/rawgo/primitives/levinu => ../../primitives/levinu

replace github.com/ericsonweah/rawgo/primitives/breslauercolussimignosi => ../../primitives/breslauercolussimignosi

replace github.com/ericsonweah/rawgo/primitives/goldbergrao => ../../primitives/goldbergrao

replace github.com/ericsonweah/rawgo/primitives/gusfieldtandem => ../../primitives/gusfieldtandem

replace github.com/ericsonweah/rawgo/primitives/weniger => ../../primitives/weniger

replace github.com/ericsonweah/rawgo/primitives/colussigalil => ../../primitives/colussigalil

replace github.com/ericsonweah/rawgo/primitives/cherkasskygoldberg => ../../primitives/cherkasskygoldberg

replace github.com/ericsonweah/rawgo/primitives/smythrun => ../../primitives/smythrun

replace github.com/ericsonweah/rawgo/primitives/borwein => ../../primitives/borwein

replace github.com/ericsonweah/rawgo/primitives/crochemoreriposta => ../../primitives/crochemoreriposta

replace github.com/ericsonweah/rawgo/primitives/orlinmaxflow => ../../primitives/orlinmaxflow

replace github.com/ericsonweah/rawgo/primitives/franeksmyth => ../../primitives/franeksmyth

replace github.com/ericsonweah/rawgo/primitives/homeier => ../../primitives/homeier

replace github.com/ericsonweah/rawgo/primitives/twoalphabet => ../../primitives/twoalphabet

replace github.com/ericsonweah/rawgo/primitives/kingrao => ../../primitives/kingrao

replace github.com/ericsonweah/rawgo/primitives/deolindalyndon => ../../primitives/deolindalyndon

replace github.com/ericsonweah/rawgo/primitives/sidiw => ../../primitives/sidiw

replace github.com/ericsonweah/rawgo/primitives/crochemorerytter => ../../primitives/crochemorerytter

replace github.com/ericsonweah/rawgo/primitives/preflowpush => ../../primitives/preflowpush

replace github.com/ericsonweah/rawgo/primitives/bannaistirling => ../../primitives/bannaistirling

replace github.com/ericsonweah/rawgo/primitives/levinutransform => ../../primitives/levinutransform

replace github.com/ericsonweah/rawgo/primitives/galilamir => ../../primitives/galilamir

replace github.com/ericsonweah/rawgo/primitives/mkmflow => ../../primitives/mkmflow

replace github.com/ericsonweah/rawgo/primitives/kolpakovruns => ../../primitives/kolpakovruns

replace github.com/ericsonweah/rawgo/primitives/brezinshanks => ../../primitives/brezinshanks

replace github.com/ericsonweah/rawgo/primitives/vishkinwitness => ../../primitives/vishkinwitness

replace github.com/ericsonweah/rawgo/primitives/karzanovflow => ../../primitives/karzanovflow

replace github.com/ericsonweah/rawgo/primitives/mainlorentzruns => ../../primitives/mainlorentzruns

replace github.com/ericsonweah/rawgo/primitives/lubkinw => ../../primitives/lubkinw

replace github.com/ericsonweah/rawgo/primitives/coleduel => ../../primitives/coleduel

replace github.com/ericsonweah/rawgo/primitives/cheriyanflow => ../../primitives/cheriyanflow

replace github.com/ericsonweah/rawgo/primitives/crochemoreiliopoulos => ../../primitives/crochemoreiliopoulos

replace github.com/ericsonweah/rawgo/primitives/wynnrho => ../../primitives/wynnrho

replace github.com/ericsonweah/rawgo/primitives/breslauerduel => ../../primitives/breslauerduel

replace github.com/ericsonweah/rawgo/primitives/ahujaorlinflow => ../../primitives/ahujaorlinflow

replace github.com/ericsonweah/rawgo/primitives/bannaikubica => ../../primitives/bannaikubica

replace github.com/ericsonweah/rawgo/primitives/levinutrans => ../../primitives/levinutrans

replace github.com/ericsonweah/rawgo/primitives/galilpark => ../../primitives/galilpark

replace github.com/ericsonweah/rawgo/primitives/gabowscaling => ../../primitives/gabowscaling

replace github.com/ericsonweah/rawgo/primitives/badkobehruns => ../../primitives/badkobehruns

replace github.com/ericsonweah/rawgo/primitives/sididtrans => ../../primitives/sididtrans

replace github.com/ericsonweah/rawgo/primitives/crochemoregalil => ../../primitives/crochemoregalil

replace github.com/ericsonweah/rawgo/primitives/sleatortarjanflow => ../../primitives/sleatortarjanflow

replace github.com/ericsonweah/rawgo/primitives/iliopoulosruns => ../../primitives/iliopoulosruns

require (
	github.com/ericsonweah/rawgo/examples/rawx-cloud v0.0.0
	github.com/ericsonweah/rawgo/examples/rawx-forge v0.0.0
	github.com/ericsonweah/rawgo/mvc v1.16.0
	github.com/ericsonweah/rawgo/primitives/config v0.2.0
	github.com/ericsonweah/rawgo/primitives/deploy v0.7.0
	github.com/ericsonweah/rawgo/primitives/journal v0.2.0
	github.com/ericsonweah/rawgo/primitives/live v0.2.0
	github.com/ericsonweah/rawgo/primitives/queue v0.3.0
	github.com/ericsonweah/rawgo/primitives/telemetry v0.2.0
	github.com/ericsonweah/rawgo/primitives/waf v0.2.0
)

require (
	github.com/ericsonweah/rawgo/primitives/aaa v0.0.0 // indirect
	github.com/ericsonweah/rawgo/primitives/aatree v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/absinterp v0.2.0 // indirect
	github.com/ericsonweah/rawgo/primitives/access v0.3.0 // indirect
	github.com/ericsonweah/rawgo/primitives/acme v0.2.0 // indirect
	github.com/ericsonweah/rawgo/primitives/actor v0.2.0 // indirect
	github.com/ericsonweah/rawgo/primitives/admin v0.5.0 // indirect
	github.com/ericsonweah/rawgo/primitives/admm v0.2.0 // indirect
	github.com/ericsonweah/rawgo/primitives/admmconvex v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/aho v0.2.0 // indirect
	github.com/ericsonweah/rawgo/primitives/ahocorasick v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/ahujaorlinflow v0.0.0 // indirect
	github.com/ericsonweah/rawgo/primitives/ahujaorlinradix v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/ai v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/aitken v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/allauzenraffinot v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/analytics v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/analyzer v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/angluin v0.2.0 // indirect
	github.com/ericsonweah/rawgo/primitives/anomaly v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/apostolico v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/apostolicobreslauer v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/apostolicogiancarlo v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/apostolicopreparata v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/arithcode v0.2.0 // indirect
	github.com/ericsonweah/rawgo/primitives/arnoldi v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/assets v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/astar v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/auction v0.2.0 // indirect
	github.com/ericsonweah/rawgo/primitives/aumanncep v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/auth v0.16.0 // indirect
	github.com/ericsonweah/rawgo/primitives/automata v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/avltree v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/badkobehruns v0.0.0 // indirect
	github.com/ericsonweah/rawgo/primitives/baezayatesgonnet v0.0.0 // indirect
	github.com/ericsonweah/rawgo/primitives/bannai v0.0.0 // indirect
	github.com/ericsonweah/rawgo/primitives/bannaikubica v0.0.0 // indirect
	github.com/ericsonweah/rawgo/primitives/bannaistirling v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/bannaitandem v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/barahonatardos v0.0.0 // indirect
	github.com/ericsonweah/rawgo/primitives/barycentric v0.0.0-00010101000000-000000000000 // indirect
	github.com/ericsonweah/rawgo/primitives/baumwelch v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/bch v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/bdd v0.2.0 // indirect
	github.com/ericsonweah/rawgo/primitives/bdf v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/belief v0.2.0 // indirect
	github.com/ericsonweah/rawgo/primitives/beliefprop v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/bellmanford v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/bem v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/benders v0.2.0 // indirect
	github.com/ericsonweah/rawgo/primitives/bendersdecomp v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/berryravindran v0.0.0 // indirect
	github.com/ericsonweah/rawgo/primitives/bft v0.2.0 // indirect
	github.com/ericsonweah/rawgo/primitives/bicg v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/bicgstab v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/biconnected v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/birkhoffvon v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/bitap v0.2.0 // indirect
	github.com/ericsonweah/rawgo/primitives/blackwell v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/blossom v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/bndm v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/booth v0.0.0 // indirect
	github.com/ericsonweah/rawgo/primitives/boruvka v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/borwein v0.0.0 // indirect
	github.com/ericsonweah/rawgo/primitives/boyermoore v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/bplustree v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/branchbound v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/brent v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/breslauercolussimignosi v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/breslauerduel v0.0.0 // indirect
	github.com/ericsonweah/rawgo/primitives/brezinshanks v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/brezinskiepsilon v0.0.0 // indirect
	github.com/ericsonweah/rawgo/primitives/brezinskilevin v0.0.0 // indirect
	github.com/ericsonweah/rawgo/primitives/brezinskitheta v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/brezinskithiele v0.0.0 // indirect
	github.com/ericsonweah/rawgo/primitives/bridge v0.2.0 // indirect
	github.com/ericsonweah/rawgo/primitives/bronkerbosch v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/broyden v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/bson v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/buchi v0.2.0 // indirect
	github.com/ericsonweah/rawgo/primitives/bulirschstoer v0.0.0 // indirect
	github.com/ericsonweah/rawgo/primitives/bwt v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/byzquorum v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/cache v0.3.0 // indirect
	github.com/ericsonweah/rawgo/primitives/cas v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/causal v0.2.0 // indirect
	github.com/ericsonweah/rawgo/primitives/cbf v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/cca v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/cdc v0.2.0 // indirect
	github.com/ericsonweah/rawgo/primitives/cdcl v0.2.0 // indirect
	github.com/ericsonweah/rawgo/primitives/cegar v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/cfrregret v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/cgs v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/changepoint v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/chanhull v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/chebyshev v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/cheriyanflow v0.0.0 // indirect
	github.com/ericsonweah/rawgo/primitives/cherkasskyblocking v0.0.0 // indirect
	github.com/ericsonweah/rawgo/primitives/cherkasskygoldberg v0.0.0 // indirect
	github.com/ericsonweah/rawgo/primitives/cholesky v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/chordal v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/choreography v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/chowliu v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/christofides v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/chuliu v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/cic v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/cicd v0.2.0 // indirect
	github.com/ericsonweah/rawgo/primitives/clenshawcurtis v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/cmaes v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/cmdp v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/coleduel v0.0.0 // indirect
	github.com/ericsonweah/rawgo/primitives/colors v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/colussi v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/colussigalil v0.0.0 // indirect
	github.com/ericsonweah/rawgo/primitives/colussihancart v0.0.0 // indirect
	github.com/ericsonweah/rawgo/primitives/commentzwalter v0.0.0 // indirect
	github.com/ericsonweah/rawgo/primitives/compliance v0.2.0 // indirect
	github.com/ericsonweah/rawgo/primitives/concurrency v0.2.0 // indirect
	github.com/ericsonweah/rawgo/primitives/conformal v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/conjugategrad v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/conjugateresidual v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/console v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/control v0.3.0 // indirect
	github.com/ericsonweah/rawgo/primitives/convexhull v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/copula v0.2.0 // indirect
	github.com/ericsonweah/rawgo/primitives/corecoalition v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/crdt v0.3.0 // indirect
	github.com/ericsonweah/rawgo/primitives/crochemore v0.0.0 // indirect
	github.com/ericsonweah/rawgo/primitives/crochemoregalil v0.0.0 // indirect
	github.com/ericsonweah/rawgo/primitives/crochemoreiliopoulos v0.0.0 // indirect
	github.com/ericsonweah/rawgo/primitives/crochemorelecroq v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/crochemoreperrin v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/crochemoreriposta v0.0.0 // indirect
	github.com/ericsonweah/rawgo/primitives/crochemoreroutine v0.0.0 // indirect
	github.com/ericsonweah/rawgo/primitives/crochemorerytter v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/crypto v0.3.0 // indirect
	github.com/ericsonweah/rawgo/primitives/csa v0.2.0 // indirect
	github.com/ericsonweah/rawgo/primitives/css v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/cvares v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/cyk v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/dantzigwolfe v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/datalog v0.2.0 // indirect
	github.com/ericsonweah/rawgo/primitives/dc3skew v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/ddl v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/dekkerroot v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/delaunay v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/deolindalyndon v0.0.0 // indirect
	github.com/ericsonweah/rawgo/primitives/dg v0.2.0 // indirect
	github.com/ericsonweah/rawgo/primitives/dialshortest v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/dijkstra v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/dinic v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/dirk v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/discovery v0.2.0 // indirect
	github.com/ericsonweah/rawgo/primitives/disruptor v0.2.0 // indirect
	github.com/ericsonweah/rawgo/primitives/dkg v0.2.0 // indirect
	github.com/ericsonweah/rawgo/primitives/dlx v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/dmd v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/dominator v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/dotenv v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/dpor v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/driftpenalty v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/drummondlevin v0.0.0 // indirect
	github.com/ericsonweah/rawgo/primitives/dsp v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/dualaveraging v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/duval v0.0.0 // indirect
	github.com/ericsonweah/rawgo/primitives/earley v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/editor v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/edmondsblossom v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/edmondsbranching v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/edmondskarp v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/egraph v0.3.0 // indirect
	github.com/ericsonweah/rawgo/primitives/eikonal v0.2.0 // indirect
	github.com/ericsonweah/rawgo/primitives/ellipsoid v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/entropy v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/eprocess v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/erasure v0.2.0 // indirect
	github.com/ericsonweah/rawgo/primitives/ergodic v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/etdrk4 v0.2.0 // indirect
	github.com/ericsonweah/rawgo/primitives/eulerian v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/eulertourtree v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/event v0.2.0 // indirect
	github.com/ericsonweah/rawgo/primitives/eventsource v0.2.0 // indirect
	github.com/ericsonweah/rawgo/primitives/evt v0.2.0 // indirect
	github.com/ericsonweah/rawgo/primitives/faker v0.2.0 // indirect
	github.com/ericsonweah/rawgo/primitives/farkasdual v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/fca v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/feature v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/fejer v0.0.0 // indirect
	github.com/ericsonweah/rawgo/primitives/fem v0.3.0 // indirect
	github.com/ericsonweah/rawgo/primitives/fhe v0.2.0 // indirect
	github.com/ericsonweah/rawgo/primitives/filonquad v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/fista v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/fjs v0.0.0 // indirect
	github.com/ericsonweah/rawgo/primitives/floaterhormann v0.0.0 // indirect
	github.com/ericsonweah/rawgo/primitives/floydcycle v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/floydwarshall v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/fmindex v0.2.0 // indirect
	github.com/ericsonweah/rawgo/primitives/fmm v0.2.0 // indirect
	github.com/ericsonweah/rawgo/primitives/fordfulkerson v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/fordsidi v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/formula v0.2.0 // indirect
	github.com/ericsonweah/rawgo/primitives/fountain v0.2.0 // indirect
	github.com/ericsonweah/rawgo/primitives/fraenkelsimpson v0.0.0 // indirect
	github.com/ericsonweah/rawgo/primitives/fraenkelsquares v0.0.0 // indirect
	github.com/ericsonweah/rawgo/primitives/franeksmyth v0.0.0 // indirect
	github.com/ericsonweah/rawgo/primitives/frankwolfe v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/frankwolfelp v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/fst v0.2.0 // indirect
	github.com/ericsonweah/rawgo/primitives/fvm v0.2.0 // indirect
	github.com/ericsonweah/rawgo/primitives/gabowmincut v0.0.0 // indirect
	github.com/ericsonweah/rawgo/primitives/gabowscaling v0.0.0 // indirect
	github.com/ericsonweah/rawgo/primitives/gabowscc v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/galeshapley v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/galilamir v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/galilgiancarlo v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/galilpark v0.0.0 // indirect
	github.com/ericsonweah/rawgo/primitives/galilseiferas v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/gametheory v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/garbled v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/gasieniecgalil v0.0.0 // indirect
	github.com/ericsonweah/rawgo/primitives/gausschebyshev v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/gausshermite v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/gaussjacobi v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/gausskronrod v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/gausslaguerre v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/gausslobatto v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/gaussquad v0.2.0 // indirect
	github.com/ericsonweah/rawgo/primitives/gaussradau v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/gcr v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/gentzen v0.11.0 // indirect
	github.com/ericsonweah/rawgo/primitives/geo v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/geodb v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/gittinsindex v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/glushkov v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/gmres v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/goldbergblocking v0.0.0 // indirect
	github.com/ericsonweah/rawgo/primitives/goldbergrao v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/goldbergtarjan v0.0.0 // indirect
	github.com/ericsonweah/rawgo/primitives/goldbergtarjanradix v0.0.0 // indirect
	github.com/ericsonweah/rawgo/primitives/goldensection v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/gomory v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/gomorycut v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/gomoryhu v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/gossip v0.2.0 // indirect
	github.com/ericsonweah/rawgo/primitives/gp v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/graggbulirsch v0.0.0 // indirect
	github.com/ericsonweah/rawgo/primitives/grahamscan v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/graph v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/graphql v0.3.0 // indirect
	github.com/ericsonweah/rawgo/primitives/grobner v0.2.0 // indirect
	github.com/ericsonweah/rawgo/primitives/gusfield v0.0.0 // indirect
	github.com/ericsonweah/rawgo/primitives/gusfieldtandem v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/halleyroot v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/haoorlin v0.0.0-00010101000000-000000000000 // indirect
	github.com/ericsonweah/rawgo/primitives/hash v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/hawkesproc v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/heavyedgepath v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/helpers v0.2.0 // indirect
	github.com/ericsonweah/rawgo/primitives/highlight v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/hinfinity v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/hjireach v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/homeier v0.0.0 // indirect
	github.com/ericsonweah/rawgo/primitives/homeierjtrans v0.0.0 // indirect
	github.com/ericsonweah/rawgo/primitives/hopcroft v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/hopcroftkarp v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/horspool v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/hott v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/html v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/http v0.2.0 // indirect
	github.com/ericsonweah/rawgo/primitives/hungarian v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/hypergraph v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/hyperprop v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/i18n v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/iam v0.2.0 // indirect
	github.com/ericsonweah/rawgo/primitives/ica v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/idrs v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/iliopoulosruns v0.0.0 // indirect
	github.com/ericsonweah/rawgo/primitives/illinoisroot v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/image v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/imex v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/inducedsa v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/infogeo v0.2.0 // indirect
	github.com/ericsonweah/rawgo/primitives/intervalode v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/ipa v0.2.0 // indirect
	github.com/ericsonweah/rawgo/primitives/isotonicreg v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/jarvismarch v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/jeuring v0.0.0 // indirect
	github.com/ericsonweah/rawgo/primitives/johnson v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/johnsonsapsp v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/js v1.0.0 // indirect
	github.com/ericsonweah/rawgo/primitives/jwt v0.3.0 // indirect
	github.com/ericsonweah/rawgo/primitives/kaczmarz v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/kalmansmooth v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/kalmanukf v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/karger v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/kargermincut v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/kargerstein v0.0.0 // indirect
	github.com/ericsonweah/rawgo/primitives/karkkainensanders v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/karmarkar v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/karpmillerrosenberg v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/karppratt v0.0.0 // indirect
	github.com/ericsonweah/rawgo/primitives/karzanovflow v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/kasai v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/kat v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/kellycriterion v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/kingrao v0.0.0 // indirect
	github.com/ericsonweah/rawgo/primitives/kirkpatrickseidel v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/kleincyclecanceling v0.0.0 // indirect
	github.com/ericsonweah/rawgo/primitives/kmp v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/knuthbendix v0.2.0 // indirect
	github.com/ericsonweah/rawgo/primitives/kolmogorov v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/kolpakovkucherov v0.0.0 // indirect
	github.com/ericsonweah/rawgo/primitives/kolpakovruns v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/koopman v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/kosarajuscc v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/kripke v0.5.0 // indirect
	github.com/ericsonweah/rawgo/primitives/kruskal v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/kubicaruns v0.0.0 // indirect
	github.com/ericsonweah/rawgo/primitives/kuhnmunkres v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/lagrangiandual v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/lanczos v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/larssonsadakane v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/lattice v0.2.0 // indirect
	github.com/ericsonweah/rawgo/primitives/lbfgs v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/lbm v0.2.0 // indirect
	github.com/ericsonweah/rawgo/primitives/ldpc v0.2.0 // indirect
	github.com/ericsonweah/rawgo/primitives/ledger v0.14.0 // indirect
	github.com/ericsonweah/rawgo/primitives/levinson v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/levinu v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/levinutrans v0.0.0 // indirect
	github.com/ericsonweah/rawgo/primitives/levinutransform v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/levinvtrans v0.0.0 // indirect
	github.com/ericsonweah/rawgo/primitives/levinweniger v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/linearlogic v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/linkcuttree v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/lobpcg v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/logger v0.2.0 // indirect
	github.com/ericsonweah/rawgo/primitives/lr1 v0.2.0 // indirect
	github.com/ericsonweah/rawgo/primitives/lsm v0.2.0 // indirect
	github.com/ericsonweah/rawgo/primitives/lsmr v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/lsp v0.2.0 // indirect
	github.com/ericsonweah/rawgo/primitives/lsqr v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/lubkinw v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/lyapunov v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/lyndon v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/lz77 v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/mail v0.3.0 // indirect
	github.com/ericsonweah/rawgo/primitives/mainlorentz v0.0.0-00010101000000-000000000000 // indirect
	github.com/ericsonweah/rawgo/primitives/mainlorentzmax v0.0.0 // indirect
	github.com/ericsonweah/rawgo/primitives/mainlorentzruns v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/mainlorentzsquares v0.0.0 // indirect
	github.com/ericsonweah/rawgo/primitives/manacher v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/manbermyers v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/matching v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/matrixprofile v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/matroid v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/matula v0.0.0 // indirect
	github.com/ericsonweah/rawgo/primitives/maxplus v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/mcp v0.2.0 // indirect
	github.com/ericsonweah/rawgo/primitives/mcts v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/meanfield v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/meanpayoff v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/mechanism v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/mehrotra v0.4.0 // indirect
	github.com/ericsonweah/rawgo/primitives/merkle v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/mesh v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/microservice v0.2.0 // indirect
	github.com/ericsonweah/rawgo/primitives/mime v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/mincostflow v0.2.0 // indirect
	github.com/ericsonweah/rawgo/primitives/minres v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/mirrorprox v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/mkmflow v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/monitor v0.2.0 // indirect
	github.com/ericsonweah/rawgo/primitives/monotonechain v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/mpc v0.2.0 // indirect
	github.com/ericsonweah/rawgo/primitives/mtl v0.2.0 // indirect
	github.com/ericsonweah/rawgo/primitives/mullerroot v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/multigrid v0.2.0 // indirect
	github.com/ericsonweah/rawgo/primitives/myersbitvector v0.0.0 // indirect
	github.com/ericsonweah/rawgo/primitives/myersdiff v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/nagamochi v0.0.0 // indirect
	github.com/ericsonweah/rawgo/primitives/nagamochiibaraki v0.0.0 // indirect
	github.com/ericsonweah/rawgo/primitives/neldermead v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/netcalc v0.2.0 // indirect
	github.com/ericsonweah/rawgo/primitives/networksimplex v0.2.0 // indirect
	github.com/ericsonweah/rawgo/primitives/newtoncotes v0.0.0-00010101000000-000000000000 // indirect
	github.com/ericsonweah/rawgo/primitives/nexosjs v0.2.0 // indirect
	github.com/ericsonweah/rawgo/primitives/nmf v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/notify v0.2.0 // indirect
	github.com/ericsonweah/rawgo/primitives/ntt v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/nystrom v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/observe v0.2.0 // indirect
	github.com/ericsonweah/rawgo/primitives/ode v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/olap v0.2.0 // indirect
	github.com/ericsonweah/rawgo/primitives/opt v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/oram v0.2.0 // indirect
	github.com/ericsonweah/rawgo/primitives/orderbook v0.2.0 // indirect
	github.com/ericsonweah/rawgo/primitives/orlinlinmincost v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/orlinmaxflow v0.0.0 // indirect
	github.com/ericsonweah/rawgo/primitives/orlinscaling v0.0.0 // indirect
	github.com/ericsonweah/rawgo/primitives/ot v0.2.0 // indirect
	github.com/ericsonweah/rawgo/primitives/outofkilter v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/overholtprocess v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/padbergrao v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/pade v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/pagerank v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/parareal v0.2.0 // indirect
	github.com/ericsonweah/rawgo/primitives/pareto v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/paritygame v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/parquet v0.2.0 // indirect
	github.com/ericsonweah/rawgo/primitives/particlefilter v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/patriciatrie v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/payment v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/pdf v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/pdhg v0.2.0 // indirect
	github.com/ericsonweah/rawgo/primitives/pdr v0.2.0 // indirect
	github.com/ericsonweah/rawgo/primitives/pegger v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/petri v0.2.0 // indirect
	github.com/ericsonweah/rawgo/primitives/pgm v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/phone v0.2.0 // indirect
	github.com/ericsonweah/rawgo/primitives/planarity v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/pm v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/polar v0.2.0 // indirect
	github.com/ericsonweah/rawgo/primitives/policy v0.2.0 // indirect
	github.com/ericsonweah/rawgo/primitives/pomdp v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/pontryagin v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/pqc v0.2.0 // indirect
	github.com/ericsonweah/rawgo/primitives/preflowpush v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/prim v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/prismmdp v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/privacy v0.2.0 // indirect
	github.com/ericsonweah/rawgo/primitives/processmine v0.2.0 // indirect
	github.com/ericsonweah/rawgo/primitives/provenance v0.2.0 // indirect
	github.com/ericsonweah/rawgo/primitives/proximalgrad v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/proxy v0.2.0 // indirect
	github.com/ericsonweah/rawgo/primitives/push v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/pushrelabel v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/pwa v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/qmr v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/qrhouseholder v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/quantum v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/queueing v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/quic v0.3.0 // indirect
	github.com/ericsonweah/rawgo/primitives/quickhull v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/rabinkarp v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/radau v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/radoszewskiruns v0.0.0 // indirect
	github.com/ericsonweah/rawgo/primitives/raft v0.3.0 // indirect
	github.com/ericsonweah/rawgo/primitives/raita v0.0.0-00010101000000-000000000000 // indirect
	github.com/ericsonweah/rawgo/primitives/ramadge v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/rawmongo v0.2.0 // indirect
	github.com/ericsonweah/rawgo/primitives/realtime v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/reconcile v0.3.0 // indirect
	github.com/ericsonweah/rawgo/primitives/redblack v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/redis v0.2.0 // indirect
	github.com/ericsonweah/rawgo/primitives/reedsolomon v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/relalg v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/relyguarantee v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/remez v0.0.0 // indirect
	github.com/ericsonweah/rawgo/primitives/repair v0.2.0 // indirect
	github.com/ericsonweah/rawgo/primitives/resilience v0.2.0 // indirect
	github.com/ericsonweah/rawgo/primitives/reversecolussi v0.0.0 // indirect
	github.com/ericsonweah/rawgo/primitives/reversefactor v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/rhmpc v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/riccati v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/ridderroot v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/rk45 v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/rkc v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/roaring v0.2.0 // indirect
	github.com/ericsonweah/rawgo/primitives/romberg v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/rosenbrock v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/roughpath v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/router v0.3.0 // indirect
	github.com/ericsonweah/rawgo/primitives/rpc v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/rpca v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/sais v0.2.0 // indirect
	github.com/ericsonweah/rawgo/primitives/sbom v0.2.0 // indirect
	github.com/ericsonweah/rawgo/primitives/scapegoattree v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/scheduler v0.2.0 // indirect
	github.com/ericsonweah/rawgo/primitives/schemareg v0.2.0 // indirect
	github.com/ericsonweah/rawgo/primitives/sde v0.4.0 // indirect
	github.com/ericsonweah/rawgo/primitives/sdfdataflow v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/sdp v0.2.0 // indirect
	github.com/ericsonweah/rawgo/primitives/sdspa v0.2.0 // indirect
	github.com/ericsonweah/rawgo/primitives/search v0.2.0 // indirect
	github.com/ericsonweah/rawgo/primitives/security v0.2.0 // indirect
	github.com/ericsonweah/rawgo/primitives/seplogic v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/servicemesh v0.2.0 // indirect
	github.com/ericsonweah/rawgo/primitives/session v0.2.0 // indirect
	github.com/ericsonweah/rawgo/primitives/sessiontype v0.2.0 // indirect
	github.com/ericsonweah/rawgo/primitives/shapley v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/sharding v0.2.0 // indirect
	github.com/ericsonweah/rawgo/primitives/sheaf v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/shiftor v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/shiloachvishkin v0.0.0 // indirect
	github.com/ericsonweah/rawgo/primitives/shubertpiyavskii v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/sididtrans v0.0.0 // indirect
	github.com/ericsonweah/rawgo/primitives/sidiw v0.0.0 // indirect
	github.com/ericsonweah/rawgo/primitives/sim v0.3.0 // indirect
	github.com/ericsonweah/rawgo/primitives/simonautomaton v0.0.0 // indirect
	github.com/ericsonweah/rawgo/primitives/simonstrings v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/simplex v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/simpsonquad v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/sinkhorn v0.3.0 // indirect
	github.com/ericsonweah/rawgo/primitives/sinkhornbary v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/sinkhornknopp v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/sketch v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/skiplist v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/sleatortarjanflow v0.0.0 // indirect
	github.com/ericsonweah/rawgo/primitives/smithsearch v0.0.0 // indirect
	github.com/ericsonweah/rawgo/primitives/smt v0.3.0 // indirect
	github.com/ericsonweah/rawgo/primitives/smythrun v0.0.0 // indirect
	github.com/ericsonweah/rawgo/primitives/sncbounds v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/solver v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/sosprog v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/spatial v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/spectral v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/spfa v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/sph v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/splaytree v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/sql v0.4.0 // indirect
	github.com/ericsonweah/rawgo/primitives/sqlite v0.17.0 // indirect
	github.com/ericsonweah/rawgo/primitives/sqp v0.2.0 // indirect
	github.com/ericsonweah/rawgo/primitives/steffensen v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/steinvariational v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/stlrobust v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/stm v0.2.0 // indirect
	github.com/ericsonweah/rawgo/primitives/stoerneville v0.0.0 // indirect
	github.com/ericsonweah/rawgo/primitives/stoerwagner v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/storage v0.3.0 // indirect
	github.com/ericsonweah/rawgo/primitives/store v0.2.0 // indirect
	github.com/ericsonweah/rawgo/primitives/stoyegusfield v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/stream v0.2.0 // indirect
	github.com/ericsonweah/rawgo/primitives/subgradient v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/submodular v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/succinct v0.2.0 // indirect
	github.com/ericsonweah/rawgo/primitives/suffixautomaton v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/sundaysearch v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/support v0.2.0 // indirect
	github.com/ericsonweah/rawgo/primitives/suurballe v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/sylvester v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/symmlq v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/symplectic v0.2.0 // indirect
	github.com/ericsonweah/rawgo/primitives/tanhsinh v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/tardosmincost v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/tarjan v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/tarjanbridge v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/tarjanlca v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/tarjanscc v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/tarjanvishkin v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/tcp v0.3.0 // indirect
	github.com/ericsonweah/rawgo/primitives/tda v0.3.0 // indirect
	github.com/ericsonweah/rawgo/primitives/tensor v0.3.0 // indirect
	github.com/ericsonweah/rawgo/primitives/test v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/tfqmr v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/thiele v0.0.0 // indirect
	github.com/ericsonweah/rawgo/primitives/thompsonsamp v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/timedauto v0.2.0 // indirect
	github.com/ericsonweah/rawgo/primitives/treap v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/treewidth v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/tropical v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/trustregion v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/tsdb v0.2.0 // indirect
	github.com/ericsonweah/rawgo/primitives/tucker v0.2.0 // indirect
	github.com/ericsonweah/rawgo/primitives/tunedbm v0.0.0 // indirect
	github.com/ericsonweah/rawgo/primitives/turbobm v0.0.0 // indirect
	github.com/ericsonweah/rawgo/primitives/tutte v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/twoalphabet v0.0.0 // indirect
	github.com/ericsonweah/rawgo/primitives/twopc v0.2.0 // indirect
	github.com/ericsonweah/rawgo/primitives/twoway v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/udp v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/ukkonen v0.2.0 // indirect
	github.com/ericsonweah/rawgo/primitives/ukkonenlcp v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/unified v0.12.0 // indirect
	github.com/ericsonweah/rawgo/primitives/validation v0.2.0 // indirect
	github.com/ericsonweah/rawgo/primitives/vass v0.2.0 // indirect
	github.com/ericsonweah/rawgo/primitives/vault v0.2.0 // indirect
	github.com/ericsonweah/rawgo/primitives/vcgmech v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/vcs v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/vector v0.2.0 // indirect
	github.com/ericsonweah/rawgo/primitives/vf2 v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/view v0.2.0 // indirect
	github.com/ericsonweah/rawgo/primitives/vishkinwitness v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/viterbihmm v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/voronoi v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/vortex v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/waldsequential v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/wasi v0.2.0 // indirect
	github.com/ericsonweah/rawgo/primitives/wasm v0.2.0 // indirect
	github.com/ericsonweah/rawgo/primitives/wassersteindro v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/waveeq v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/wavelet v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/waveletrg v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/wbtree v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/webrtc v0.2.0 // indirect
	github.com/ericsonweah/rawgo/primitives/weintraubcyclecanceling v0.0.0 // indirect
	github.com/ericsonweah/rawgo/primitives/weniger v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/weno v0.2.0 // indirect
	github.com/ericsonweah/rawgo/primitives/wire v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/workflow v0.2.0 // indirect
	github.com/ericsonweah/rawgo/primitives/ws v0.2.0 // indirect
	github.com/ericsonweah/rawgo/primitives/wumanber v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/wynnepsilon v0.0.0 // indirect
	github.com/ericsonweah/rawgo/primitives/wynnrho v0.0.0 // indirect
	github.com/ericsonweah/rawgo/primitives/yen v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/zalgorithm v0.1.0 // indirect
	github.com/ericsonweah/rawgo/primitives/zhutakaoka v0.0.0 // indirect
	github.com/ericsonweah/rawgo/primitives/zkp v0.2.0 // indirect
	github.com/ericsonweah/rawgo/primitives/zonotope v0.1.0 // indirect
)

replace github.com/ericsonweah/rawgo/primitives/brezinskithiele => ../../primitives/brezinskithiele

replace github.com/ericsonweah/rawgo/primitives/gasieniecgalil => ../../primitives/gasieniecgalil

replace github.com/ericsonweah/rawgo/primitives/goldbergblocking => ../../primitives/goldbergblocking

replace github.com/ericsonweah/rawgo/primitives/radoszewskiruns => ../../primitives/radoszewskiruns

replace github.com/ericsonweah/rawgo/primitives/brezinskiepsilon => ../../primitives/brezinskiepsilon

replace github.com/ericsonweah/rawgo/primitives/crochemorelecroq => ../../primitives/crochemorelecroq

replace github.com/ericsonweah/rawgo/primitives/ahujaorlinradix => ../../primitives/ahujaorlinradix

replace github.com/ericsonweah/rawgo/primitives/bannaitandem => ../../primitives/bannaitandem

replace github.com/ericsonweah/rawgo/primitives/levinweniger => ../../primitives/levinweniger

replace github.com/ericsonweah/rawgo/primitives/colussihancart => ../../primitives/colussihancart

replace github.com/ericsonweah/rawgo/primitives/goldbergtarjanradix => ../../primitives/goldbergtarjanradix

replace github.com/ericsonweah/rawgo/primitives/mainlorentzsquares => ../../primitives/mainlorentzsquares

replace github.com/ericsonweah/rawgo/primitives/brezinskilevin => ../../primitives/brezinskilevin

replace github.com/ericsonweah/rawgo/primitives/allauzenraffinot => ../../primitives/allauzenraffinot

replace github.com/ericsonweah/rawgo/primitives/tardosmincost => ../../primitives/tardosmincost

replace github.com/ericsonweah/rawgo/primitives/stoyegusfield => ../../primitives/stoyegusfield

replace github.com/ericsonweah/rawgo/primitives/brezinskitheta => ../../primitives/brezinskitheta

replace github.com/ericsonweah/rawgo/primitives/wumanber => ../../primitives/wumanber

replace github.com/ericsonweah/rawgo/primitives/outofkilter => ../../primitives/outofkilter

replace github.com/ericsonweah/rawgo/primitives/apostolicobreslauer => ../../primitives/apostolicobreslauer

replace github.com/ericsonweah/rawgo/primitives/overholtprocess => ../../primitives/overholtprocess

replace github.com/ericsonweah/rawgo/primitives/commentzwalter => ../../primitives/commentzwalter

replace github.com/ericsonweah/rawgo/primitives/kleincyclecanceling => ../../primitives/kleincyclecanceling

replace github.com/ericsonweah/rawgo/primitives/crochemoreroutine => ../../primitives/crochemoreroutine

replace github.com/ericsonweah/rawgo/primitives/levinvtrans => ../../primitives/levinvtrans

replace github.com/ericsonweah/rawgo/primitives/baezayatesgonnet => ../../primitives/baezayatesgonnet

replace github.com/ericsonweah/rawgo/primitives/barahonatardos => ../../primitives/barahonatardos

replace github.com/ericsonweah/rawgo/primitives/mainlorentzmax => ../../primitives/mainlorentzmax

replace github.com/ericsonweah/rawgo/primitives/drummondlevin => ../../primitives/drummondlevin

replace github.com/ericsonweah/rawgo/primitives/myersbitvector => ../../primitives/myersbitvector

replace github.com/ericsonweah/rawgo/primitives/weintraubcyclecanceling => ../../primitives/weintraubcyclecanceling

replace github.com/ericsonweah/rawgo/primitives/fraenkelsimpson => ../../primitives/fraenkelsimpson

replace github.com/ericsonweah/rawgo/primitives/homeierjtrans => ../../primitives/homeierjtrans

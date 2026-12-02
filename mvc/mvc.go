// Package mvc provides RawGo's opinionated full-stack MVC application framework
// composed directly from the public APIs of RawGo's 616 standalone primitives.
// For lean applications needing only the 20 core web/application primitives with
// opt-in domain packs, see github.com/ericsonweah/rawgo/mvc/core and github.com/ericsonweah/rawgo/mvc/packs/*.
package mvc

import (
	"context"
	"crypto/ecdsa"
	"crypto/rand"
	"crypto/x509"
	"database/sql"
	"errors"
	"fmt"
	"html/template"
	"io"
	"io/fs"
	"log/slog"
	mathrand "math/rand/v2"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ericsonweah/rawgo/mvc/core"
	"github.com/ericsonweah/rawgo/mvc/packs/admin"
	"github.com/ericsonweah/rawgo/primitives/access"
	rawadmin "github.com/ericsonweah/rawgo/primitives/admin"
	"github.com/ericsonweah/rawgo/primitives/ai"
	"github.com/ericsonweah/rawgo/primitives/analytics"
	rawassets "github.com/ericsonweah/rawgo/primitives/assets"
	"github.com/ericsonweah/rawgo/primitives/auth"
	"github.com/ericsonweah/rawgo/primitives/cache"
	"github.com/ericsonweah/rawgo/primitives/cicd"
	"github.com/ericsonweah/rawgo/primitives/colors"
	"github.com/ericsonweah/rawgo/primitives/concurrency"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/console"
	"github.com/ericsonweah/rawgo/primitives/crypto"
	"github.com/ericsonweah/rawgo/primitives/css"
	"github.com/ericsonweah/rawgo/primitives/discovery"
	"github.com/ericsonweah/rawgo/primitives/dotenv"
	"github.com/ericsonweah/rawgo/primitives/editor"
	"github.com/ericsonweah/rawgo/primitives/event"
	"github.com/ericsonweah/rawgo/primitives/faker"
	"github.com/ericsonweah/rawgo/primitives/feature"
	"github.com/ericsonweah/rawgo/primitives/hash"
	"github.com/ericsonweah/rawgo/primitives/highlight"
	rawhttp "github.com/ericsonweah/rawgo/primitives/http"
	"github.com/ericsonweah/rawgo/primitives/i18n"
	rawimage "github.com/ericsonweah/rawgo/primitives/image"
	"github.com/ericsonweah/rawgo/primitives/journal"
	"github.com/ericsonweah/rawgo/primitives/jwt"
	"github.com/ericsonweah/rawgo/primitives/live"
	rawlogger "github.com/ericsonweah/rawgo/primitives/logger"
	"github.com/ericsonweah/rawgo/primitives/mail"
	"github.com/ericsonweah/rawgo/primitives/microservice"
	rawmime "github.com/ericsonweah/rawgo/primitives/mime"
	"github.com/ericsonweah/rawgo/primitives/monitor"
	"github.com/ericsonweah/rawgo/primitives/nexosjs"
	"github.com/ericsonweah/rawgo/primitives/notify"
	"github.com/ericsonweah/rawgo/primitives/observe"
	"github.com/ericsonweah/rawgo/primitives/payment"
	"github.com/ericsonweah/rawgo/primitives/pdf"
	"github.com/ericsonweah/rawgo/primitives/phone"
	"github.com/ericsonweah/rawgo/primitives/pm"
	"github.com/ericsonweah/rawgo/primitives/proxy"
	"github.com/ericsonweah/rawgo/primitives/push"
	"github.com/ericsonweah/rawgo/primitives/pwa"
	"github.com/ericsonweah/rawgo/primitives/queue"
	"github.com/ericsonweah/rawgo/primitives/rawmongo"
	"github.com/ericsonweah/rawgo/primitives/realtime"
	"github.com/ericsonweah/rawgo/primitives/reconcile"
	"github.com/ericsonweah/rawgo/primitives/redis"
	"github.com/ericsonweah/rawgo/primitives/resilience"
	"github.com/ericsonweah/rawgo/primitives/router"
	"github.com/ericsonweah/rawgo/primitives/rpc"
	"github.com/ericsonweah/rawgo/primitives/scheduler"
	"github.com/ericsonweah/rawgo/primitives/sdspa"
	"github.com/ericsonweah/rawgo/primitives/search"
	"github.com/ericsonweah/rawgo/primitives/security"
	"github.com/ericsonweah/rawgo/primitives/session"
	rawsql "github.com/ericsonweah/rawgo/primitives/sql"
	"github.com/ericsonweah/rawgo/primitives/storage"
	"github.com/ericsonweah/rawgo/primitives/store"
	"github.com/ericsonweah/rawgo/primitives/support"
	rawtcp "github.com/ericsonweah/rawgo/primitives/tcp"
	"github.com/ericsonweah/rawgo/primitives/telemetry"
	rawudp "github.com/ericsonweah/rawgo/primitives/udp"
	rawunified "github.com/ericsonweah/rawgo/primitives/unified"
	"github.com/ericsonweah/rawgo/primitives/validation"
	"github.com/ericsonweah/rawgo/primitives/vector"
	"github.com/ericsonweah/rawgo/primitives/view"
	rawws "github.com/ericsonweah/rawgo/primitives/ws"
)

// IntegratedPrimitive records the module path and version of a primitive composed by MVC.
type IntegratedPrimitive struct {
	Name       string `json:"name"`
	ModulePath string `json:"module_path"`
	Version    string `json:"version"`
}

var integratedPrimitivePatchOverrides = map[string]string{
	"absinterp":         "v0.2.1",
	"acme":              "v0.2.1",
	"ahujaorlinradix":   "v0.1.1",
	"anomaly":           "v0.1.1",
	"assets":            "v0.1.1",
	"auction":           "v0.2.1",
	"aumanncep":         "v0.1.1",
	"auth":              "v0.16.1",
	"bannai":            "v0.1.1",
	"bft":               "v0.2.1",
	"biconnected":       "v0.1.2",
	"bplustree":         "v0.1.1",
	"bridge":            "v0.2.1",
	"buchi":             "v0.2.1",
	"cas":               "v0.1.1",
	"causal":            "v0.2.1",
	"cdc":               "v0.2.1",
	"colussi":           "v0.1.1",
	"colussigalil":      "v0.1.1",
	"console":           "v0.1.1",
	"control":           "v0.3.1",
	"crdt":              "v0.3.1",
	"crypto":            "v0.3.1",
	"css":               "v0.1.1",
	"cvares":            "v0.1.1",
	"datalog":           "v0.2.1",
	"delaunay":          "v0.1.1",
	"deploy":            "v0.7.1",
	"discovery":         "v0.2.1",
	"dominator":         "v0.1.1",
	"duval":             "v0.1.1",
	"editor":            "v0.1.1",
	"egraph":            "v0.3.1",
	"erasure":           "v0.2.1",
	"event":             "v0.2.1",
	"feature":           "v0.1.1",
	"fhe":               "v0.2.1",
	"galeshapley":       "v0.1.1",
	"geo":               "v0.1.1",
	"highlight":         "v0.1.1",
	"html":              "v0.1.1",
	"http":              "v0.2.1",
	"iam":               "v0.2.1",
	"journal":           "v0.2.1",
	"jwt":               "v0.3.1",
	"kellycriterion":    "v0.1.1",
	"kirkpatrickseidel": "v0.1.1",
	"live":              "v0.2.1",
	"lsp":               "v0.2.1",
	"meanpayoff":        "v0.1.1",
	"merkle":            "v0.1.1",
	"mime":              "v0.1.1",
	"monotonechain":     "v0.1.1",
	"mpc":               "v0.2.1",
	"nagamochiibaraki":  "v0.1.2",
	"nexosjs":           "v0.2.1",
	"observe":           "v0.2.1",
	"olap":              "v0.2.1",
	"oram":              "v0.2.1",
	"padbergrao":        "v0.1.2",
	"payment":           "v0.1.1",
	"pdf":               "v0.1.1",
	"petri":             "v0.2.1",
	"pm":                "v0.1.1",
	"policy":            "v0.2.1",
	"pqc":               "v0.2.1",
	"privacy":           "v0.2.1",
	"proxy":             "v0.2.1",
	"push":              "v0.1.1",
	"pwa":               "v0.1.1",
	"quic":              "v0.3.1",
	"quickhull":         "v0.1.1",
	"raft":              "v0.3.1",
	"realtime":          "v0.1.1",
	"reconcile":         "v0.3.2",
	"redblack":          "v0.1.1",
	"redis":             "v0.2.1",
	"resilience":        "v0.2.1",
	"rpc":               "v0.1.1",
	"sbom":              "v0.2.1",
	"scheduler":         "v0.2.1",
	"sde":               "v0.4.1",
	"sdspa":             "v0.2.1",
	"security":          "v0.2.1",
	"servicemesh":       "v0.2.1",
	"sessiontype":       "v0.2.1",
	"sim":               "v0.3.1",
	"simplex":           "v0.1.1",
	"sinkhorn":          "v0.3.1",
	"sketch":            "v0.1.1",
	"sleatortarjanflow": "v0.1.1",
	"smt":               "v0.3.1",
	"sql":               "v0.4.1",
	"sqlite":            "v0.17.1",
	"storage":           "v0.3.1",
	"subgradient":       "v0.1.1",
	"tda":               "v0.3.1",
	"telemetry":         "v0.2.1",
	"tfqmr":             "v0.1.1",
	"timedauto":         "v0.2.1",
	"udp":               "v0.1.1",
	"unified":           "v0.12.1",
	"validation":        "v0.2.1",
	"vault":             "v0.2.1",
	"waf":               "v0.2.1",
	"wasm":              "v0.2.1",
	"waveletrg":         "v0.1.1",
	"workflow":          "v0.2.1",
	"ws":                "v0.2.1",
	"wumanber":          "v0.1.2",
	"zkp":               "v0.2.1",
}

// IntegratedPrimitives returns the manifest of standalone primitives composed by mvc.
func IntegratedPrimitives() []IntegratedPrimitive {
	names := []string{
		"dotenv", "config", "console", "colors", "concurrency", "resilience", "assets", "css", "discovery", "bson", "hash", "jwt", "auth", "access", "faker", "observe",
		"monitor", "validation", "support", "helpers", "cicd", "highlight", "html", "editor", "mime", "http", "tcp", "udp", "ws", "unified", "security", "session",
		"router", "store", "sql", "rawmongo", "cache", "redis", "view", "js", "sdspa", "queue", "scheduler", "event", "realtime", "live", "mail", "notify",
		"push", "pwa", "storage", "microservice", "phone", "payment", "pm", "journal", "logger", "rpc", "proxy", "bridge", "reconcile", "test", "ai", "search",
		"i18n", "feature", "vector", "pdf", "image", "graphql", "telemetry", "crypto", "analytics", "geo", "workflow", "wasm", "raft", "lsm", "stream", "policy",
		"mesh", "graph", "crdt", "waf", "deploy", "tsdb", "actor", "vcs", "vault", "olap", "servicemesh", "eventsource", "solver", "tensor", "webrtc", "ledger",
		"analyzer", "roaring", "quic", "privacy", "formula", "pqc", "sketch", "twopc", "wire", "parquet", "stm", "zkp", "sharding", "erasure", "bft", "cdc",
		"petri", "fhe", "datalog", "anomaly", "wasi", "mpc", "spatial", "sim", "fmindex", "bdd", "dsp", "automata", "gossip", "pgm", "opt", "wavelet",
		"oram", "tda", "mechanism", "entropy", "pareto", "cas", "quantum", "sessiontype", "causal", "absinterp", "ode", "netcalc", "succinct", "ot", "fountain", "egraph",
		"dkg", "processmine", "sde", "gametheory", "csa", "control", "ipa", "spectral", "mtl", "infogeo", "vass", "reedsolomon", "orderbook", "lattice", "provenance", "queueing",
		"delaunay", "fca", "evt", "tucker", "timedauto", "gp", "matroid", "ukkonen", "shapley", "copula", "treewidth", "matching", "tropical", "ergodic", "chordal", "kalmansmooth",
		"kolmogorov", "lbm", "tutte", "particlefilter", "aho", "fem", "auction", "changepoint", "hypergraph", "grobner", "belief", "mincostflow", "waveeq", "cdcl", "baumwelch", "multigrid",
		"lyapunov", "pushrelabel", "ica", "earley", "fvm", "christofides", "nystrom", "kripke", "bem", "gomoryhu", "cca", "cyk", "sph", "stoerwagner", "nmf", "lr1",
		"eikonal", "hopcroft", "admm", "dominator", "vortex", "angluin", "sinkhorn", "pegger", "dmd", "karger", "rpca", "glushkov", "rk45", "blossom", "frankwolfe", "bwt",
		"symplectic", "tarjan", "lbfgs", "lz77", "chebyshev", "dinic", "lanczos", "knuthbendix", "weno", "johnson", "arnoldi", "arithcode", "bdf", "voronoi", "riccati", "chowliu",
		"mcts", "nexosjs", "iam", "compliance", "sbom", "disruptor", "schemareg", "geodb", "chuliu", "mehrotra", "buchi", "ldpc", "suurballe", "bicgstab", "myersdiff", "radau",
		"hopcroftkarp", "fista", "sais", "rosenbrock", "yen", "cmaes", "manacher", "dirk", "networksimplex", "trustregion", "lyndon", "imex", "gomory", "sqp", "bitap", "rkc",
		"vf2", "pade", "pdr", "polar", "dlx", "broyden", "smt", "ntt", "benders", "lobpcg", "repair", "etdrk4", "planarity", "sdp", "fst", "dg",
		"acme", "sqlite", "mcp", "lsp", "bronkerbosch", "pdhg", "bch", "fmm", "sylvester", "gentzen", "gaussquad", "parareal", "admin", "aaa", "aatree", "admmconvex",
		"ahocorasick", "ahujaorlinflow", "ahujaorlinradix", "aitken", "allauzenraffinot", "apostolico", "apostolicobreslauer", "apostolicogiancarlo", "apostolicopreparata", "astar", "aumanncep", "avltree", "badkobehruns", "baezayatesgonnet", "bannai", "bannaikubica",
		"bannaistirling", "bannaitandem", "barahonatardos", "barycentric", "beliefprop", "bellmanford", "bendersdecomp", "berryravindran", "bicg", "biconnected", "birkhoffvon", "blackwell", "bndm", "booth", "boruvka", "borwein",
		"boyermoore", "bplustree", "branchbound", "brent", "breslauercolussimignosi", "breslauerduel", "brezinshanks", "brezinskiepsilon", "brezinskilevin", "brezinskitheta", "brezinskithiele", "bulirschstoer", "byzquorum", "cbf", "cegar", "cfrregret",
		"cgs", "chanhull", "cheriyanflow", "cherkasskyblocking", "cherkasskygoldberg", "cholesky", "choreography", "cic", "clenshawcurtis", "cmdp", "coleduel", "colussi", "colussigalil", "colussihancart", "commentzwalter", "conformal",
		"conjugategrad", "conjugateresidual", "convexhull", "corecoalition", "crochemore", "crochemoregalil", "crochemoreiliopoulos", "crochemorelecroq", "crochemoreperrin", "crochemoreriposta", "crochemoreroutine", "crochemorerytter", "cvares", "dantzigwolfe", "dc3skew", "ddl",
		"dekkerroot", "deolindalyndon", "dialshortest", "dijkstra", "dpor", "driftpenalty", "drummondlevin", "dualaveraging", "duval", "edmondsblossom", "edmondsbranching", "edmondskarp", "ellipsoid", "eprocess", "eulerian", "eulertourtree",
		"farkasdual", "fejer", "filonquad", "fjs", "floaterhormann", "floydcycle", "floydwarshall", "fordfulkerson", "fordsidi", "fraenkelsimpson", "fraenkelsquares", "franeksmyth", "frankwolfelp", "gabowmincut", "gabowscaling", "gabowscc",
		"galeshapley", "galilamir", "galilgiancarlo", "galilpark", "galilseiferas", "garbled", "gasieniecgalil", "gausschebyshev", "gausshermite", "gaussjacobi", "gausskronrod", "gausslaguerre", "gausslobatto", "gaussradau", "gcr", "gittinsindex",
		"gmres", "goldbergblocking", "goldbergrao", "goldbergtarjan", "goldbergtarjanradix", "goldensection", "gomorycut", "graggbulirsch", "grahamscan", "gusfield", "gusfieldtandem", "halleyroot", "haoorlin", "hawkesproc", "heavyedgepath", "hinfinity",
		"hjireach", "homeier", "homeierjtrans", "horspool", "hott", "hungarian", "hyperprop", "idrs", "iliopoulosruns", "illinoisroot", "inducedsa", "intervalode", "isotonicreg", "jarvismarch", "jeuring", "johnsonsapsp",
		"kaczmarz", "kalmanukf", "kargermincut", "kargerstein", "karkkainensanders", "karmarkar", "karpmillerrosenberg", "karppratt", "karzanovflow", "kasai", "kat", "kellycriterion", "kingrao", "kirkpatrickseidel", "kleincyclecanceling", "kmp",
		"kolpakovkucherov", "kolpakovruns", "koopman", "kosarajuscc", "kruskal", "kubicaruns", "kuhnmunkres", "lagrangiandual", "larssonsadakane", "levinson", "levinu", "levinutrans", "levinutransform", "levinvtrans", "levinweniger", "linearlogic",
		"linkcuttree", "lsmr", "lsqr", "lubkinw", "mainlorentz", "mainlorentzmax", "mainlorentzruns", "mainlorentzsquares", "manbermyers", "matrixprofile", "matula", "maxplus", "meanfield", "meanpayoff", "merkle", "minres",
		"mirrorprox", "mkmflow", "monotonechain", "mullerroot", "myersbitvector", "nagamochi", "nagamochiibaraki", "neldermead", "newtoncotes", "orlinlinmincost", "orlinmaxflow", "orlinscaling", "outofkilter", "overholtprocess", "padbergrao", "pagerank",
		"paritygame", "patriciatrie", "pomdp", "pontryagin", "preflowpush", "prim", "prismmdp", "proximalgrad", "qmr", "qrhouseholder", "quickhull", "rabinkarp", "radoszewskiruns", "raita", "ramadge", "redblack",
		"relalg", "relyguarantee", "remez", "reversecolussi", "reversefactor", "rhmpc", "ridderroot", "romberg", "roughpath", "scapegoattree", "sdfdataflow", "seplogic", "sheaf", "shiftor", "shiloachvishkin", "shubertpiyavskii",
		"sididtrans", "sidiw", "simonautomaton", "simonstrings", "simplex", "simpsonquad", "sinkhornbary", "sinkhornknopp", "skiplist", "sleatortarjanflow", "smithsearch", "smythrun", "sncbounds", "sosprog", "spfa", "splaytree",
		"steffensen", "steinvariational", "stlrobust", "stoerneville", "stoyegusfield", "subgradient", "submodular", "suffixautomaton", "sundaysearch", "symmlq", "tanhsinh", "tardosmincost", "tarjanbridge", "tarjanlca", "tarjanscc", "tarjanvishkin",
		"tfqmr", "thiele", "thompsonsamp", "treap", "tunedbm", "turbobm", "twoalphabet", "twoway", "ukkonenlcp", "vcgmech", "vishkinwitness", "viterbihmm", "waldsequential", "wassersteindro", "waveletrg", "wbtree",
		"weintraubcyclecanceling", "weniger", "wumanber", "wynnepsilon", "wynnrho", "zalgorithm", "zhutakaoka", "zonotope",
	}
	out := make([]IntegratedPrimitive, len(names))
	for i, n := range names {
		ver := "v0.1.0"
		if n == "faker" || n == "notify" || n == "microservice" || n == "phone" || n == "observe" || n == "monitor" || n == "validation" || n == "support" || n == "helpers" || n == "cicd" || n == "http" || n == "ws" || n == "security" || n == "stream" || n == "vault" || n == "store" || n == "bridge" || n == "actor" || n == "gossip" || n == "tsdb" || n == "lsm" || n == "discovery" || n == "servicemesh" || n == "event" || n == "formula" || n == "gaussquad" || n == "live" || n == "rawmongo" || n == "sdspa" || n == "telemetry" || n == "view" || n == "belief" || n == "causal" || n == "evt" || n == "copula" || n == "sessiontype" || n == "workflow" || n == "mtl" || n == "symplectic" || n == "lattice" || n == "ot" || n == "infogeo" || n == "pdr" || n == "bft" || n == "eikonal" || n == "zkp" || n == "wasm" || n == "wasi" || n == "cdc" || n == "dkg" || n == "mpc" || n == "fhe" || n == "ipa" || n == "mcp" || n == "vector" || n == "absinterp" || n == "buchi" || n == "dg" || n == "parareal" || n == "parquet" || n == "roaring" || n == "orderbook" || n == "auction" || n == "pqc" || n == "oram" || n == "privacy" || n == "datalog" || n == "nexosjs" || n == "erasure" || n == "timedauto" || n == "fmm" || n == "etdrk4" || n == "tucker" || n == "olap" || n == "fmindex" || n == "succinct" || n == "mincostflow" || n == "policy" || n == "bdd" || n == "sbom" || n == "disruptor" || n == "stm" || n == "fountain" || n == "cdcl" || n == "lsp" || n == "petri" || n == "multigrid" || n == "weno" || n == "grobner" || n == "fst" || n == "sais" || n == "csa" || n == "benders" || n == "acme" || n == "waf" || n == "provenance" || n == "compliance" || n == "twopc" || n == "sharding" || n == "netcalc" || n == "webrtc" || n == "lr1" || n == "knuthbendix" || n == "processmine" || n == "sdp" || n == "pdhg" || n == "fvm" || n == "iam" || n == "resilience" || n == "proxy" || n == "session" || n == "scheduler" || n == "concurrency" || n == "journal" || n == "logger" || n == "redis" || n == "search" || n == "config" || n == "ukkonen" || n == "aho" || n == "bitap" || n == "repair" || n == "arithcode" || n == "networksimplex" || n == "schemareg" || n == "eventsource" || n == "ldpc" || n == "polar" || n == "angluin" || n == "vass" || n == "admm" || n == "sqp" || n == "lbm" {
			ver = "v0.2.0"
		} else if n == "storage" || n == "tcp" || n == "access" || n == "queue" || n == "mail" || n == "router" || n == "sim" || n == "tensor" || n == "sinkhorn" || n == "tda" || n == "control" || n == "raft" || n == "smt" || n == "fem" || n == "quic" || n == "crdt" || n == "egraph" || n == "cache" || n == "reconcile" || n == "jwt" || n == "crypto" || n == "graphql" {
			ver = "v0.3.0"
		} else if n == "mehrotra" || n == "sde" || n == "sql" {
			ver = "v0.4.0"
		} else if n == "kripke" || n == "admin" {
			ver = "v0.5.0"
		} else if n == "deploy" {
			ver = "v0.7.0"
		} else if n == "gentzen" {
			ver = "v0.11.0"
		} else if n == "unified" {
			ver = "v0.12.0"
		} else if n == "ledger" {
			ver = "v0.14.0"
		} else if n == "auth" {
			ver = "v0.16.0"
		} else if n == "sqlite" {
			ver = "v0.17.0"
		} else if n == "js" {
			ver = "v1.0.0"
		}
		if bumped, ok := integratedPrimitivePatchOverrides[n]; ok {
			ver = bumped
		}
		out[i] = IntegratedPrimitive{
			Name:       n,
			ModulePath: "github.com/ericsonweah/rawgo/primitives/" + n,
			Version:    ver,
		}
	}
	return out
}

// PrincipalResolver loads a security.Principal from a session UserID or Bearer token.
type PrincipalResolver func(ctx context.Context, userID string) (*security.Principal, error)

// OperationFunc represents a reusable domain/business operation that can be invoked
// identically from HTTP controllers, CLI commands, and background queue workers.
type OperationFunc func(ctx context.Context, app *App, input map[string]any) (any, error)

// Options configures an MVC App instance.
type Options struct {
	Config                     *config.Config
	DotEnvDir                  string
	DotEnvFiles                []dotenv.FileSpec
	DotEnvLayer                *dotenv.LayerOptions
	DotEnvExampleFile          string
	DotEnvApplyToProcess       bool
	DotEnvOverrideProcess      bool
	DataDir                    string
	ViewsDir                   string
	ReactiveDir                string
	FrontendDir                string
	LogWriter                  io.Writer
	PrincipalResolver          PrincipalResolver
	TemplateFuncs              template.FuncMap
	EnableRateLimit            bool
	RateLimitPerMin            int
	CacheOptions               *cache.Options
	EnablePersistentFileCache  bool
	RedisOptions               *redis.Options
	EnableRedisCacheTier       bool
	EnableRedisSessionStore    bool
	EnableRedisQueueBroker     bool
	EnableRedisSchedulerLeases bool
	// SessionStore overrides the default file/Redis selection. The caller owns
	// its lifecycle; sharing a store requires consistent cookie keys across apps.
	SessionStore session.Store
	// QueueBroker overrides the default local WAL file queue with a shared
	// multi-worker DistributedBroker (e.g. *queue.SQLBroker or *queue.KVBroker).
	QueueBroker queue.DistributedBroker
	// SchedulerLeaseCoordinator enables multi-host OnOneServer fencing across
	// Scheduler instances (e.g. *scheduler.SQLLeaseCoordinator or *scheduler.KVLeaseCoordinator).
	SchedulerLeaseCoordinator scheduler.LeaseCoordinator
	MongoOptions              *rawmongo.ClientOptions
	MongoDatabase             string
	PasswordConfig            *hash.PasswordConfig
	FakerConfig               *faker.Config
	JournalOptions            *journal.Options
	LoggerConfig              *rawlogger.Config
	ProxyConfig               *proxy.Config
	ReconcileConfig           *reconcile.Config
	ConcurrencyConfig         *concurrency.ExecutorConfig
	ConcurrencyBudgetConfig   *concurrency.BudgetConfig
	ResilienceConfig          *ResilienceIntegrationConfig
	PWAConfig                 *pwa.Config
	SQLConfig                 *rawsql.Config
	CSSOptions                *css.BundleOptions
	HighlightOptions          *highlight.Options
	ViewsFS                   fs.FS
	ThemesFS                  fs.FS
	ActiveThemeID             string
	EditorConfig              *editor.ServerConfig
	AIConfig                  *ai.ClientConfig
	SearchOptions             *search.Options
	EnablePersistentSearch    bool
	DefaultLocale             string
	EnablePersistentFeatures  bool
	VectorOptions             *vector.Options
	EnablePersistentVectors   bool
	PDFOptions                *pdf.Options
	ImageOptions              *rawimage.ProcessorOptions
	GraphQLOptions            *GraphQLOptions
	EnablePersistentAnalytics bool
	EnablePersistentRaft      bool
	EnablePersistentStreams   bool
	EnablePersistentTSDB      bool
	EnablePersistentCRDT      bool
	DisableAutoVaultUnseal    bool
}

// LiveEnvelope represents a @rawgo/reactive LiveProtocol v2 envelope.
type LiveEnvelope struct {
	Version     int    `json:"version"`
	ID          string `json:"id"`
	Type        string `json:"type"`
	ComponentID string `json:"componentId,omitempty"`
	Generation  *int   `json:"generation,omitempty"`
	Sequence    uint64 `json:"sequence,omitempty"`
	AckID       string `json:"ackId,omitempty"`
	Timestamp   int64  `json:"timestamp"`
	TraceID     string `json:"traceId,omitempty"`
	Payload     any    `json:"payload"`
}

// App is an integrated RawGo MVC application instance with explicit resource ownership
// and zero global state so multiple instances can run concurrently in complete isolation.
type App struct {
	DotEnv                     *dotenv.Environment
	DotEnvApplied              *dotenv.AppliedChanges
	Config                     *config.Config
	DataDir                    string
	ViewsDir                   string
	FrontendDir                string
	Logger                     *observe.Logger
	Metrics                    *observe.MetricsRegistry
	Health                     *observe.HealthChecker
	Inspector                  *observe.InspectorHub
	Hasher                     *security.PasswordHasher
	Passwords                  *hash.PasswordManager
	KeyHierarchy               *hash.KeyHierarchy
	WebhookSigner              *hash.WebhookSigner
	TokenSigner                *security.TokenSigner
	JWT                        *security.JWTManager
	JWTService                 *jwt.Manager
	JWTKeyRing                 *jwt.KeyRing
	JWTRevocations             *jwt.MemoryRevocationList
	JWTReuseDetector           *jwt.RefreshReuseDetector
	AESCipher                  *security.AESCipher
	TOTP                       *security.TOTPManager
	CSRF                       *security.CSRFProtector
	RateLimiter                *security.RateLimiter
	Gate                       *security.Gate
	SecurityAuditor            *security.SecurityAuditor
	TokenBucketLimiter         *security.TokenBucketLimiter
	ConcurrencyLimiter         *security.ConcurrencyLimiter
	SecurityPolicyEngine       *security.PolicyEngine
	SecurityNonceStore         *security.NonceStore
	SecurityWebhookSigner      *security.WebhookSigner
	SecurityWebhookVerifier    *security.WebhookVerifier
	SignedRequestAuth          *security.SignedRequestAuth
	SSRFSafeClient             *http.Client
	Access                     *access.Engine
	AccessStore                access.Store
	AccessFileStore            *access.FileStore
	AccessGuard                *access.OperationGuard
	ReBAC                      *ReBACEngine
	Faker                      *faker.Faker
	Auth                       *auth.Authenticator
	AuthGate                   *auth.Gate
	AuthBridge                 auth.SessionBridge
	AuthInbox                  *auth.MemoryChallengeInbox
	Sessions                   *session.Manager
	Router                     *router.Router
	MessageDispatcher          *router.Dispatcher[map[string]any]
	CommandDispatcher          *router.Dispatcher[map[string]any]
	DB                         *store.DB
	Migrator                   *store.Migrator
	Seeders                    *store.SeederRunner
	SQL                        *rawsql.DB
	SQLMigrator                *rawsql.Migrator
	MongoClient                *rawmongo.Client
	MongoDB                    *rawmongo.Database
	MongoMigrator              *rawmongo.Migrator
	Cache                      *cache.Cache
	Redis                      *cache.RedisEngine
	RedisPool                  *redis.Client
	Assets                     *view.AssetManager
	AssetServer                *rawassets.Server
	AssetResolver              *rawassets.Resolver
	VirtualAssets              *rawassets.DynamicSource
	CSSBundle                  *css.Bundle
	CSSHandler                 *css.Handler
	ThemeRegistry              *css.ThemeRegistry
	Themes                     *core.ThemeCoordinator
	Colors                     *colors.Renderer
	Highlighter                *highlight.Highlighter
	HighlightOptions           *highlight.Options
	EditorServer               *editor.Server
	EditorStore                editor.DocumentStore
	EditorRegistry             *editor.ExtensionRegistry
	AI                         *ai.Client
	AIBudget                   *ai.BudgetTracker
	Agents                     *AgentWorkflowEngine
	Search                     *search.Engine
	I18n                       *i18n.Catalog
	Features                   *feature.Engine
	Vectors                    *vector.Index
	PDFOptions                 pdf.Options
	ImageProcessor             *rawimage.Processor
	GraphQL                    *GraphQLEngine
	Cluster                    *ClusterMesh
	Telemetry                  *telemetry.Tracer
	Crypto                     *crypto.KeyRing
	Analytics                  *analytics.Engine
	Outbox                     *CDCOutboxEngine
	MIMERegistry               *rawmime.Registry
	Views                      *view.Engine
	SDSPA                      *sdspa.Engine
	Queue                      *queue.Queue
	Scheduler                  *scheduler.Scheduler
	Events                     *event.Bus
	CEP                        *CEPEngine
	EventFabricSecret          []byte
	EventFabricSeen            *event.SeenEventWindow
	Realtime                   *realtime.Broker
	Presence                   *realtime.PresenceHub
	Live                       *realtime.LiveHub
	LiveEngine                 *live.Engine
	LiveStore                  *MVCLiveStore
	Mailer                     *mail.SMTPClient
	MailTemplates              *mail.TemplateRegistry
	MailQueue                  *mail.MailQueue
	MailCapture                *mail.MemoryTransport
	Notifications              *notify.Dispatcher
	Notifier                   *notify.Dispatcher
	NotificationPreferences    *notify.MemoryPreferenceStore
	NotificationOutbox         *notify.MemoryOutboxStore
	Push                       *push.Sender
	PushKeyRing                *push.VAPIDKeyRing
	PushSubscriptions          *MVCSubscriptionRegistry
	Storage                    *storage.Storage
	ServiceRegistry            *microservice.InMemoryRegistry
	ServiceClient              *microservice.Client
	ServiceAuth                *microservice.ServiceAuthenticator
	ServiceBroker              *microservice.EventBroker
	Saga                       *microservice.SagaOrchestrator
	PhoneRegistry              *phone.MetadataRegistry
	PhoneProvider              *phone.MemoryTelephonyProvider
	PhoneVerifier              *phone.VerificationService
	Monitor                    *monitor.Monitor
	MonitorExporter            *monitor.MemoryExporter
	ValidatorEngine            *validation.Engine
	SupportSingleflight        *support.Group[string, any]
	CICD                       *cicd.Engine
	HTTPServer                 *rawhttp.Server
	TCPServer                  *rawtcp.Server
	UDPServer                  *rawudp.Server
	WSServer                   *rawws.Server
	UnifiedServer              *rawunified.Server
	ModelEventHub              *MultiprotocolModelEventHub
	Payment                    *payment.Engine
	PaymentDeterministic       *payment.DeterministicProvider
	ProcessManager             *pm.Supervisor
	Console                    *console.App
	Discovery                  *discovery.Registry
	DiscoveryCache             *discovery.CachingResolver
	DiscoveryServer            *discovery.Server
	DiscoveryAgent             *discovery.Agent
	Journal                    *journal.Journal
	Reconcile                  *reconcile.Engine
	ReconcileLedger            *reconcile.FileEffectLedger
	ReconcileRouter            *ReconcileRouter
	Sagas                      *SagaEngine
	Geo                        *GeoEngine
	Workflows                  *WorkflowEngine
	Wasm                       *WasmEngine
	Chaos                      *ChaosCoordinator
	Raft                       *RaftCoordinator
	HybridSearch               *HybridRAGCoordinator
	OTLP                       *OTLPProfilerCoordinator
	LSM                        *LSMManager
	Streams                    *StreamManager
	Policy                     *PolicyManager
	Mesh                       *MeshManager
	Graph                      *GraphManager
	CRDT                       *CRDTManager
	WAF                        *WAFManager
	Deploy                     *DeployManager
	TSDB                       *TSDBManager
	Actors                     *ActorManager
	VCS                        *VCSManager
	Vault                      *VaultManager
	OLAP                       *OLAPManager
	ServiceMesh                *ServiceMeshManager
	EventSourcing              *EventSourcingManager
	Solver                     *SolverManager
	Tensor                     *TensorManager
	WebRTC                     *WebRTCManager
	Ledger                     *LedgerManager
	Analyzer                   *AnalyzerManager
	Roaring                    *RoaringManager
	QUIC                       *QUICManager
	Privacy                    *PrivacyManager
	Formula                    *FormulaManager
	PQC                        *PQCManager
	Sketch                     *SketchManager
	TwoPC                      *TwoPCManager
	Wire                       *WireManager
	Parquet                    *ParquetManager
	STM                        *STMManager
	ZKP                        *ZKPManager
	Sharding                   *ShardingManager
	Erasure                    *ErasureManager
	BFT                        *BFTManager
	CDCDedup                   *CDCDedupManager
	Petri                      *PetriManager
	FHE                        *FHEManager
	Datalog                    *DatalogManager
	Anomaly                    *AnomalyManager
	WASI                       *WASIManager
	MPC                        *MPCManager
	Spatial                    *SpatialManager
	Sim                        *SimManager
	FMIndex                    *FMIndexManager
	BDD                        *BDDManager
	DSP                        *DSPManager
	Automata                   *AutomataManager
	Gossip                     *GossipManager
	PGM                        *PGMManager
	Opt                        *OptManager
	Wavelet                    *WaveletManager
	ORAM                       *ORAMManager
	TDA                        *TDAManager
	Mechanism                  *MechanismManager
	Entropy                    *EntropyManager
	Pareto                     *ParetoManager
	CAS                        *CASManager
	Quantum                    *QuantumManager
	SessionType                *SessionTypeManager
	Causal                     *CausalManager
	AbsInterp                  *AbsInterpManager
	ODE                        *ODEManager
	NetCalc                    *NetCalcManager
	Succinct                   *SuccinctManager
	OT                         *OTManager
	Fountain                   *FountainManager
	EGraph                     *EGraphManager
	DKG                        *DKGManager
	ProcessMine                *ProcessMineManager
	SDE                        *SDEManager
	GameTheory                 *GameTheoryManager
	CSA                        *CSAManager
	Control                    *ControlManager
	IPA                        *IPAManager
	Spectral                   *SpectralManager
	MTL                        *MTLManager
	InfoGeo                    *InfoGeoManager
	VASS                       *VASSManager
	ReedSolomon                *ReedSolomonManager
	OrderBook                  *OrderBookManager
	Lattice                    *LatticeManager
	Provenance                 *ProvenanceManager
	Queueing                   *QueueingManager
	Delaunay                   *DelaunayManager
	FCA                        *FCAManager
	EVT                        *EVTManager
	Tucker                     *TuckerManager
	TimedAuto                  *TimedAutoManager
	GP                         *GPManager
	Matroid                    *MatroidManager
	Ukkonen                    *UkkonenManager
	Shapley                    *ShapleyManager
	Copula                     *CopulaManager
	Treewidth                  *TreewidthManager
	Matching                   *MatchingManager
	Tropical                   *TropicalManager
	Ergodic                    *ErgodicManager
	Chordal                    *ChordalManager
	KalmanSmooth               *KalmanSmoothManager
	Kolmogorov                 *KolmogorovManager
	LBM                        *LBMManager
	Tutte                      *TutteManager
	ParticleFilter             *ParticleFilterManager
	Aho                        *AhoManager
	FEM                        *FEMManager
	Auction                    *AuctionManager
	Changepoint                *ChangepointManager
	Hypergraph                 *HypergraphManager
	Grobner                    *GrobnerManager
	Belief                     *BeliefManager
	MinCostFlow                *MinCostFlowManager
	WaveEq                     *WaveEqManager
	CDCL                       *CDCLManager
	BaumWelch                  *BaumWelchManager
	Multigrid                  *MultigridManager
	Lyapunov                   *LyapunovManager
	PushRelabel                *PushRelabelManager
	ICA                        *ICAManager
	Earley                     *EarleyManager
	FVM                        *FVMManager
	Christofides               *ChristofidesManager
	Nystrom                    *NystromManager
	Kripke                     *KripkeManager
	BEM                        *BEMManager
	GomoryHu                   *GomoryHuManager
	CCA                        *CCAManager
	CYK                        *CYKManager
	SPH                        *SPHManager
	StoerWagner                *StoerWagnerManager
	NMF                        *NMFManager
	LR1                        *LR1Manager
	Eikonal                    *EikonalManager
	Hopcroft                   *HopcroftManager
	ADMM                       *ADMMManager
	Dominator                  *DominatorManager
	Vortex                     *VortexManager
	Angluin                    *AngluinManager
	Sinkhorn                   *SinkhornManager
	Pegger                     *PeggerManager
	DMD                        *DMDManager
	Karger                     *KargerManager
	RPCA                       *RPCAManager
	Glushkov                   *GlushkovManager
	RK45                       *RK45Manager
	Blossom                    *BlossomManager
	FrankWolfe                 *FrankWolfeManager
	BWT                        *BWTManager
	Symplectic                 *SymplecticManager
	Tarjan                     *TarjanManager
	LBFGS                      *LBFGSManager
	LZ77                       *LZ77Manager
	Chebyshev                  *ChebyshevManager
	Dinic                      *DinicManager
	Lanczos                    *LanczosManager
	KnuthBendix                *KnuthBendixManager
	WENO                       *WENOManager
	Johnson                    *JohnsonManager
	Arnoldi                    *ArnoldiManager
	ArithCode                  *ArithCodeManager
	BDF                        *BDFManager
	Voronoi                    *VoronoiManager
	Riccati                    *RiccatiManager
	ChowLiu                    *ChowLiuManager
	MCTS                       *MCTSManager
	Nexos                      *nexosjs.Server
	IAM                        *IAMManager
	Compliance                 *ComplianceManager
	SBOM                       *SBOMManager
	Disruptor                  *DisruptorManager
	SchemaReg                  *SchemaRegManager
	GeoDB                      *GeoDBManager
	ChuLiu                     *ChuLiuManager
	Mehrotra                   *MehrotraManager
	Buchi                      *BuchiManager
	LDPC                       *LDPCManager
	Suurballe                  *SuurballeManager
	BiCGSTAB                   *BiCGSTABManager
	MyersDiff                  *MyersDiffManager
	Radau                      *RadauManager
	HopcroftKarp               *HopcroftKarpManager
	FISTA                      *FISTAManager
	SAIS                       *SAISManager
	Rosenbrock                 *RosenbrockManager
	Yen                        *YenManager
	CMAES                      *CMAESManager
	Manacher                   *ManacherManager
	DIRK                       *DIRKManager
	NetworkSimplex             *NetworkSimplexManager
	TrustRegion                *TrustRegionManager
	Lyndon                     *LyndonManager
	IMEX                       *IMEXManager
	VF2                        *VF2Manager
	Pade                       *PadeManager
	PDR                        *PDRManager
	Polar                      *PolarManager
	DLX                        *DLXManager
	Broyden                    *BroydenManager
	SMT                        *SMTManager
	EpistemicAI                *EpistemicAIManager
	QuantRisk                  *QuantRiskManager
	SciComp                    *SciCompManager
	NTT                        *NTTManager
	Gomory                     *GomoryManager
	SQP                        *SQPManager
	Bitap                      *BitapManager
	RKC                        *RKCManager
	Benders                    *BendersManager
	LOBPCG                     *LOBPCGManager
	RePair                     *RePairManager
	ETDRK4                     *ETDRK4Manager
	Planarity                  *PlanarityManager
	SDP                        *SDPManager
	FST                        *FSTManager
	DG                         *DGManager
	SQLite                     *SQLiteManager
	MCP                        *MCPManager
	LSP                        *LSPManager
	BronKerbosch               *BronKerboschManager
	PDHG                       *PDHGManager
	BCH                        *BCHManager
	FMM                        *FMMManager
	Sylvester                  *SylvesterManager
	Gentzen                    *GentzenManager
	GaussQuad                  *GaussQuadManager
	Parareal                   *PararealManager
	Concurrency                *concurrency.Executor
	ConcurrencyBudget          *concurrency.Budget
	Resilience                 *resilience.Pipeline
	ResilienceBulkhead         *resilience.Bulkhead
	ResilienceHTTPClient       *http.Client
	ResilienceRoundTripper     *resilience.HTTPRoundTripper
	ResilienceKeyedRateLimiter *resilience.KeyedRateLimiter
	ResilienceKeyedBreakers    *resilience.KeyedCircuitBreakers
	ResilienceKeyedBulkheads   *resilience.KeyedBulkheads
	StructuredLogger           *rawlogger.Logger
	LogLevel                   *rawlogger.DynamicLevel
	RotatingLogPath            string
	RPCServer                  *rpc.Server
	RPCClient                  *rpc.Client
	RPCEpochFence              *rpc.FileEpochFenceStore
	Proxy                      *proxy.Proxy
	PWA                        *pwa.Engine
	OAuth2Server               *auth.OAuth2Server
	GNAP                       *auth.GNAPServer
	PQHybridPubKey             *auth.X25519MLKEM768PublicKey
	PQHybridPrivKey            *auth.X25519MLKEM768PrivateKey
	SCIM                       *auth.SCIMServer
	SSF                        *auth.SSFStreamServer
	AdminResources             *AdminResourceRegistry
	AdminPanel                 *rawadmin.Panel
	AdminThemeBridge           *admin.UnifiedThemeBridge
	MailSuppressions           *mail.SuppressionList
	NotificationInbox          notify.InboxStore
	HybridOutbox               *HybridOutboxManager
	CPUBudget                  *rawunified.CPUExecutionBudget
	subprocessPoolsMu          sync.Mutex
	subprocessPools            []*rawunified.SubprocessExecutionPool
	adaptiveLimitersMu         sync.RWMutex
	adaptiveLimiters           map[string]*rawunified.AdaptiveConcurrencyLimiter
	hitlessCoordsMu            sync.RWMutex
	hitlessCoords              map[string]*rawunified.HitlessHandoffCoordinator
	drainControllersMu         sync.RWMutex
	drainControllers           map[string]*rawunified.DrainController
	fairQueueSchedulersMu      sync.RWMutex
	fairQueueSchedulers        map[string]*rawunified.TenantFairQueueScheduler
	deadlineControllersMu      sync.RWMutex
	deadlineControllers        map[string]*rawunified.DeadlineBudgetController
	codelControllersMu         sync.RWMutex
	codelControllers           map[string]*rawunified.CoDelLifoAdmissionController
	costLimitersMu             sync.RWMutex
	costLimiters               map[string]*rawunified.CostWeightedTokenLimiter
	oauthCredSigKey            *ecdsa.PrivateKey
	httpSigNonceCache          *auth.HTTPSignatureNonceCache
	eventMetricLimiter         *event.TopicMetricsLimiter
	logWriter                  io.Writer

	localServicesMu           sync.RWMutex
	localServices             map[string]*microservice.Service
	principalResolver         PrincipalResolver
	operationsMu              sync.RWMutex
	operations                map[string]OperationFunc
	operationSpanNames        map[string]string
	typedOperations           map[string]any
	operationsSnap            atomic.Pointer[map[string]mvcRegisteredOp]
	typedOpsSnap              atomic.Pointer[map[string]mvcRegisteredTypedOp]
	wsSessionsMu              sync.RWMutex
	wsSessions                map[string]trackedWSSession
	builtInProtectedRoutes    map[string]map[string]bool
	builtInInspectorEventSubs atomic.Int64
	cachedNodeID              string
	eventsPublishedCounter    *observe.Counter
	opCompletedEventCounter   *observe.Counter
	eventByNameCountersMu     sync.Mutex
	eventByNameCounters       atomic.Pointer[map[string]*observe.Counter]

	broadcastMu          sync.RWMutex
	broadcastPatterns    []string
	hasBroadcastPatterns atomic.Bool

	redisPoolActive        bool
	enableRedisCacheTier   bool
	cacheFileBackend       *cache.FileBackend
	mongoActive            bool
	mongoMigrationsCount   int
	disableAutoVaultUnseal bool

	lifecycleMu     sync.Mutex
	started         bool
	stopped         bool
	bgCancel        context.CancelFunc
	inspectorCancel context.CancelFunc
}

// DefaultSchema returns the standard configuration validation rules for an MVC App.
func DefaultSchema() []config.Rule {
	return []config.Rule{
		{Key: "APP_NAME", Default: "RawGo Application", Type: config.TypeString},
		{Key: "APP_ENV", Default: "development", AllowedValues: []string{"development", "test", "testing", "production"}},
		{Key: "HTTP_ADDR", Default: "127.0.0.1:8080", Type: config.TypeString},
		{Key: "APP_SECRET", Required: true, Sensitive: true, Validator: func(val string) error {
			if len(strings.TrimSpace(val)) < 16 {
				return errors.New("must be at least 16 characters")
			}
			return nil
		}},
		{Key: "APP_PREVIOUS_SECRET", Default: "", Sensitive: true, Type: config.TypeString},
		{Key: "DATA_DIR", Required: true, Type: config.TypeString},
		{Key: "SQL_DSN", Default: "", Sensitive: true, Type: config.TypeString},
		{Key: "SQL_DRIVER", Default: "", Type: config.TypeString},
		{Key: "SQL_DIALECT", Default: "", Type: config.TypeString},
		{Key: "MONGO_URI", Default: "", Sensitive: true, Type: config.TypeString},
		{Key: "MONGO_DB", Default: "rawgo_app", Type: config.TypeString},
		{Key: "REDIS_URL", Default: "", Sensitive: true, Type: config.TypeString},
		{Key: "SMTP_ADDR", Default: "", Type: config.TypeString},
		{Key: "SMTP_FROM", Default: "noreply@rawgo.local", Type: config.TypeString},
		{Key: "QUEUE_WORKERS", Default: "2", Type: config.TypeInt},
		{Key: "MAX_UPLOAD_BYTES", Default: "5242880", Type: config.TypeInt},
	}
}

// WithDotEnv adapts a resolved *dotenv.Environment into a config.LoaderFunc
// through both primitives' public APIs without coupling rawgo-dotenv and rawgo-config.
func WithDotEnv(env *dotenv.Environment) config.LoaderFunc {
	return func(dst map[string]string) error {
		if env == nil {
			return nil
		}
		for k, v := range env.Map() {
			dst[strings.TrimSpace(strings.ToUpper(k))] = v
		}
		return nil
	}
}

var cachedTestAuthPasswordHasher = sync.OnceValue(auth.TestPasswordHasher)

var cachedFreshMVCStoreFiles = sync.OnceValues(func() (map[string][]byte, error) {
	tmpDir, err := os.MkdirTemp("", "rawgo-mvc-store-seed-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmpDir)

	ctx := context.Background()
	sysCtx := store.WithRLSBypass(ctx)
	db, err := store.Open(tmpDir)
	if err != nil {
		return nil, err
	}
	for _, fn := range []func() error{
		func() error { return db.EnsureCDCOutboxTables(ctx) },
		func() error { return db.EnsureSagaTables(sysCtx) },
		func() error { return db.EnsureReBACTables(sysCtx) },
		func() error { return db.EnsureWorkflowTables(ctx) },
		func() error { return db.EnsureRaftTables(ctx) },
		func() error { return db.EnsureLSMTables(ctx) },
		func() error { return db.EnsureStreamTables(ctx) },
		func() error { return db.EnsureGraphTables(ctx) },
		func() error { return db.EnsureEventSourceTables(ctx) },
	} {
		if err := fn(); err != nil {
			_ = db.Close()
			return nil, err
		}
	}
	if err := db.Compact(ctx); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := db.Close(); err != nil {
		return nil, err
	}

	entries, err := os.ReadDir(tmpDir)
	if err != nil {
		return nil, err
	}
	files := make(map[string][]byte, len(entries))
	for _, ent := range entries {
		if ent.IsDir() {
			continue
		}
		raw, rErr := os.ReadFile(filepath.Join(tmpDir, ent.Name()))
		if rErr != nil {
			return nil, rErr
		}
		files[ent.Name()] = raw
	}
	return files, nil
})

func seedFreshMVCStoreDir(dbDir string) {
	if strings.TrimSpace(dbDir) == "" {
		return
	}
	if entries, err := os.ReadDir(dbDir); err == nil && len(entries) > 0 {
		return
	}
	files, err := cachedFreshMVCStoreFiles()
	if err != nil || len(files) == 0 {
		return
	}
	if err := os.MkdirAll(dbDir, 0o755); err != nil {
		return
	}
	for name, raw := range files {
		_ = os.WriteFile(filepath.Join(dbDir, name), raw, 0o600)
	}
}

// New constructs and wires an MVC App from Options without starting background workers
// or opening network listeners. Call Start(ctx) to start background workers and migrations.
func New(opts Options) (*App, error) {
	cfg := opts.Config
	if cfg == nil {
		cfg = config.New()
	}

	var loadedEnv *dotenv.Environment
	var appliedEnv *dotenv.AppliedChanges
	if opts.DotEnvLayer != nil {
		layer := *opts.DotEnvLayer
		if opts.DotEnvOverrideProcess {
			layer.OverrideProcessEnv = true
		}
		var err error
		loadedEnv, err = dotenv.LoadLayered(layer)
		if err != nil {
			return nil, err
		}
	} else if len(opts.DotEnvFiles) > 0 {
		var err error
		loadedEnv, err = dotenv.LoadFiles(opts.DotEnvFiles, dotenv.Options{
			ProcessEnvPrecedence: !opts.DotEnvOverrideProcess,
		})
		if err != nil {
			return nil, err
		}
	} else if opts.DotEnvDir != "" {
		explicitEnv, _ := cfg.Get("APP_ENV")
		layerOpts := dotenv.LayerOptions{
			Dir:                  opts.DotEnvDir,
			Environment:          explicitEnv,
			DetectEnvironmentKey: "APP_ENV",
			EnableLocalOverrides: true,
			OverrideProcessEnv:   opts.DotEnvOverrideProcess,
		}
		var err error
		loadedEnv, err = dotenv.LoadLayered(layerOpts)
		if err != nil {
			return nil, err
		}
	}

	if opts.DotEnvExampleFile != "" {
		report, err := dotenv.ValidateExampleFile(loadedEnv, opts.DotEnvExampleFile, dotenv.ExampleCheckOptions{
			DisallowEmptyForRequired: true,
			AllowProcessEnv:          !opts.DotEnvOverrideProcess,
			LookupEnv:                os.LookupEnv,
		})
		if err != nil {
			return nil, err
		}
		if err := report.Err(); err != nil {
			return nil, err
		}
	}

	if loadedEnv != nil {
		for _, entry := range loadedEnv.Entries() {
			if _, alreadySet := cfg.Get(entry.Key); !alreadySet {
				cfg.Set(entry.Key, entry.Value)
			}
			if entry.Sensitive {
				cfg.MarkSensitive(entry.Key)
			}
		}
		if opts.DotEnvApplyToProcess {
			var err error
			appliedEnv, err = dotenv.Apply(loadedEnv, dotenv.ApplyOptions{
				OverrideExisting: opts.DotEnvOverrideProcess,
			})
			if err != nil {
				return nil, err
			}
		}
	}

	if opts.DataDir != "" {
		cfg.Set("DATA_DIR", opts.DataDir)
	}
	if err := cfg.Validate(DefaultSchema()...); err != nil {
		return nil, err
	}

	dataDir := cfg.String("DATA_DIR", "")
	secretBytes := []byte(cfg.Secret("APP_SECRET").Expose())

	logger := observe.NewLogger(observe.LoggerOptions{
		Writer:       opts.LogWriter,
		Level:        slog.LevelInfo,
		JSONFormat:   true,
		RingCapacity: 512,
	})
	if loadedEnv != nil {
		for _, d := range loadedEnv.Diagnostics() {
			if d.Severity == dotenv.SeverityWarning {
				logger.Slog().Warn("dotenv diagnostic",
					"code", string(d.Code),
					"file", d.File,
					"line", d.Line,
					"key", d.Key,
					"message", d.Message,
				)
			}
		}
	}
	metrics := observe.NewMetricsRegistry()
	health := observe.NewHealthChecker(2 * time.Second)

	// Security & Hashing primitives
	iters := 15000
	if cfg.String("APP_ENV", "") == "production" {
		iters = security.DefaultPBKDF2Iterations
	}
	hasher := security.NewPasswordHasher(iters)
	var prevSecretBytes [][]byte
	if prev := strings.TrimSpace(cfg.Secret("APP_PREVIOUS_SECRET").Expose()); len(prev) >= 16 {
		prevSecretBytes = append(prevSecretBytes, []byte(prev))
	}

	var pwCfg hash.PasswordConfig
	if opts.PasswordConfig != nil {
		pwCfg = *opts.PasswordConfig
	} else if cfg.String("APP_ENV", "") == "production" {
		pwCfg = hash.DefaultPasswordConfig()
	} else {
		pwCfg = hash.PasswordConfig{
			Algorithm: hash.PasswordArgon2id,
			Argon2: hash.Argon2Params{
				MemoryKiB: 1024,
				TimeCost:  2,
				Threads:   2,
				KeyLength: 32,
			},
			PBKDF2Iterations: iters,
			SaltLength:       16,
			KeyLength:        32,
		}
	}
	passwords, err := hash.NewPasswordManager(pwCfg)
	if err != nil {
		return nil, err
	}
	keyHierarchy, err := hash.NewKeyHierarchy(hash.SHA256, cfg.String("APP_NAME", "rawgo"), secretBytes, nil)
	if err != nil {
		return nil, err
	}
	webhookSigner, err := hash.NewWebhookSigner(hash.SHA256, 5*time.Minute, secretBytes, prevSecretBytes...)
	if err != nil {
		return nil, err
	}

	signer, err := security.NewTokenSignerRing(secretBytes, prevSecretBytes...)
	if err != nil {
		return nil, err
	}
	jwtKeySecret, err := security.DeriveKey(secretBytes, "rawgo-mvc-jwt-hs256", 32)
	if err != nil {
		return nil, err
	}
	primaryJWTKey, err := security.NewHMACKey("mvc-primary", security.AlgHS256, jwtKeySecret)
	if err != nil {
		return nil, err
	}
	var fallbackJWTKeys []security.JWTKey
	for i, ps := range prevSecretBytes {
		if pkSecret, err := security.DeriveKey(ps, "rawgo-mvc-jwt-hs256", 32); err == nil {
			if fk, err := security.NewHMACKey(fmt.Sprintf("mvc-prev-%d", i+1), security.AlgHS256, pkSecret); err == nil {
				fallbackJWTKeys = append(fallbackJWTKeys, fk)
			}
		}
	}
	jwtRing := security.NewKeyRing(primaryJWTKey, fallbackJWTKeys...)
	jwtMgr, err := security.NewJWTManager(security.JWTManagerOptions{
		KeyRing:    jwtRing,
		Issuer:     cfg.String("APP_NAME", "rawgo.local"),
		AccessTTL:  15 * time.Minute,
		RefreshTTL: 7 * 24 * time.Hour,
	})
	if err != nil {
		return nil, err
	}

	// Standalone rawgo-jwt primitive (github.com/ericsonweah/rawgo/primitives/jwt) composed via its public API.
	rawPrimaryJWTKey, err := jwt.NewHMACKey("mvc-primary", jwt.HS256, jwtKeySecret)
	if err != nil {
		return nil, err
	}
	var rawFallbackJWTKeys []*jwt.Key
	for i, ps := range prevSecretBytes {
		if pkSecret, err := security.DeriveKey(ps, "rawgo-mvc-jwt-hs256", 32); err == nil {
			if fk, err := jwt.NewHMACKey(fmt.Sprintf("mvc-prev-%d", i+1), jwt.HS256, pkSecret); err == nil {
				rawFallbackJWTKeys = append(rawFallbackJWTKeys, fk)
			}
		}
	}
	rawJWTKeyRing, err := jwt.NewKeyRing(rawPrimaryJWTKey, rawFallbackJWTKeys...)
	if err != nil {
		return nil, err
	}
	rawJWTRevocations := jwt.NewMemoryRevocationList()
	rawJWTReuseDetector := jwt.NewRefreshReuseDetector()
	rawJWTService, err := jwt.NewManager(jwt.ManagerConfig{
		KeyRing:              rawJWTKeyRing,
		Issuer:               cfg.String("APP_NAME", "rawgo.local"),
		AccessTTL:            15 * time.Minute,
		RefreshTTL:           7 * 24 * time.Hour,
		ClockSkew:            30 * time.Second,
		AllowedAlgorithms:    []jwt.Algorithm{jwt.HS256, jwt.HS384, jwt.HS512, jwt.Ed25519, jwt.EdDSA, jwt.ES256, jwt.ES384, jwt.ES512, jwt.RS256, jwt.PS256},
		RevocationList:       rawJWTRevocations,
		RefreshReuseDetector: rawJWTReuseDetector,
	})
	if err != nil {
		return nil, err
	}
	aesCipher, err := security.NewAESCipherRing(secretBytes, prevSecretBytes...)
	if err != nil {
		return nil, err
	}
	totp := security.NewTOTPManager(cfg.String("APP_NAME", "RawGo"))
	csrf, err := security.NewCSRFProtector(security.CSRFOptions{
		Secret:       secretBytes,
		SecureCookie: cfg.String("APP_ENV", "") == "production",
	})
	if err != nil {
		return nil, err
	}
	rateLimit := opts.RateLimitPerMin
	if rateLimit <= 0 {
		rateLimit = 300
	}
	limiter := security.NewRateLimiter(rateLimit, time.Minute, 4096)
	gate := security.NewGate("admin")

	// Event Bus primitive (created ahead of RedisPool so Redis telemetry observer can publish events)
	events := event.NewBus(false)

	// Standalone rawgo-redis primitive (github.com/ericsonweah/rawgo/primitives/redis) composed via its public API.
	// Construction opens zero sockets or goroutines; connections start explicitly on Start(ctx) or command use.
	var rOpts redis.Options
	redisPoolActive := false
	if opts.RedisOptions != nil {
		rOpts = *opts.RedisOptions
		redisPoolActive = true
	} else if rawURL := strings.TrimSpace(cfg.Secret("REDIS_URL").Expose()); rawURL != "" {
		parsedOpts, err := redis.ParseURL(rawURL)
		if err != nil {
			return nil, fmt.Errorf("mvc: invalid REDIS_URL: %w", err)
		}
		rOpts = parsedOpts
		redisPoolActive = true
	}
	prevObs := rOpts.Observer
	rOpts.Observer = func(ctx context.Context, eventName string, meta map[string]any) {
		if prevObs != nil {
			prevObs(ctx, eventName, meta)
		}
		if ctx == nil {
			ctx = context.Background()
		}
		metrics.Counter("rawgo_redis_pool_events_total").Inc()
		_ = events.Publish(ctx, event.Event{
			Name:     eventName,
			Source:   "redis",
			Payload:  meta,
			Metadata: meta,
		})
	}
	redisPool := redis.NewClient(rOpts)

	// Session primitive (durable file store by default, or Redis-backed KVStore when EnableRedisSessionStore is set)
	var sessStore session.Store
	if opts.SessionStore != nil {
		sessStore = opts.SessionStore
	} else if opts.EnableRedisSessionStore && redisPoolActive {
		sessStore = session.NewKVStore(NewRedisSessionBackend(redisPool), "rawgo:sess:")
	} else {
		fsStore, err := session.NewFileStore(filepath.Join(dataDir, "sessions"))
		if err != nil {
			return nil, err
		}
		sessStore = fsStore
	}
	sessKey, err := security.DeriveKey(secretBytes, "rawgo-mvc-session-cookie", 32)
	if err != nil {
		return nil, err
	}
	var prevSessKeys [][]byte
	for _, ps := range prevSecretBytes {
		if pk, err := security.DeriveKey(ps, "rawgo-mvc-session-cookie", 32); err == nil {
			prevSessKeys = append(prevSessKeys, pk)
		}
	}
	sessionEventsCounter := metrics.Counter("rawgo_session_events_total")
	sessMgr, err := session.NewManager(session.Options{
		Store:            sessStore,
		Secret:           sessKey,
		PreviousSecrets:  prevSessKeys,
		IdleTimeout:      2 * time.Hour,
		AbsoluteLifetime: 24 * time.Hour,
		SecureCookie:     cfg.String("APP_ENV", "") == "production",
		Observer: func(ctx context.Context, evt session.Event) {
			if ctx == nil {
				ctx = context.Background()
			}
			sessionEventsCounter.Inc()
			meta := map[string]any{
				"kind":              string(evt.Kind),
				"session_id_prefix": evt.SessionIDPrefix,
				"user_id":           evt.UserID,
				"client_ip":         evt.ClientIP,
			}
			if evt.Err != nil {
				meta["error"] = evt.Err.Error()
			}
			_ = events.Publish(ctx, event.Event{
				Name:     string(evt.Kind),
				Source:   "session",
				Payload:  meta,
				Metadata: meta,
			})
		},
	})
	if err != nil {
		return nil, err
	}

	// Durable Store primitive
	dbDir := filepath.Join(dataDir, "db")
	if cfg.String("APP_ENV", "") != "production" {
		seedFreshMVCStoreDir(dbDir)
	}
	db, err := store.Open(dbDir)
	if err != nil {
		return nil, err
	}
	if storeAESKey, derr := security.DeriveKey(secretBytes, "rawgo-mvc-store-column-aes256", 32); derr == nil {
		db.SetEncryptionKey(storeAESKey)
	}
	health.Register("store", db.Ping)

	// Standalone rawgo-rawmongo primitive (github.com/ericsonweah/rawgo/primitives/rawmongo) composed via its public API.
	// Construction opens zero sockets or goroutines; connections start explicitly on Start(ctx) or command use.
	var mongoClient *rawmongo.Client
	var mongoDB *rawmongo.Database
	var mongoMigrator *rawmongo.Migrator
	mongoActive := false
	var mOpts *rawmongo.ClientOptions
	if opts.MongoOptions != nil {
		cp := *opts.MongoOptions
		mOpts = &cp
		mongoActive = true
	} else if rawURI := strings.TrimSpace(cfg.Secret("MONGO_URI").Expose()); rawURI != "" {
		parsedOpts, err := rawmongo.ParseURI(rawURI)
		if err != nil {
			_ = db.Close()
			return nil, fmt.Errorf("mvc: invalid MONGO_URI: %w", err)
		}
		mOpts = parsedOpts
		mongoActive = true
	}
	if mongoActive && mOpts != nil {
		if mOpts.AppName == "" || mOpts.AppName == "rawgo-rawmongo" {
			mOpts.AppName = cfg.String("APP_NAME", "rawgo-mvc")
		}
		prevCmdMon := mOpts.CommandMonitor
		mOpts.CommandMonitor = &rawmongo.CommandMonitor{
			Started: func(ctx context.Context, evt rawmongo.CommandEvent) {
				if prevCmdMon != nil && prevCmdMon.Started != nil {
					prevCmdMon.Started(ctx, evt)
				}
				if ctx == nil {
					ctx = context.Background()
				}
				metrics.Counter("rawgo_mongo_commands_started_total").Inc()
				_ = events.Publish(ctx, event.Event{
					Name:   "mongo.command.started",
					Source: "rawmongo",
					Metadata: map[string]any{
						"command":  evt.CommandName,
						"database": evt.Database,
						"address":  evt.ConnectionAddr,
						"redacted": evt.Redacted,
					},
				})
			},
			Succeeded: func(ctx context.Context, evt rawmongo.CommandEvent) {
				if prevCmdMon != nil && prevCmdMon.Succeeded != nil {
					prevCmdMon.Succeeded(ctx, evt)
				}
				if ctx == nil {
					ctx = context.Background()
				}
				metrics.Counter("rawgo_mongo_commands_succeeded_total").Inc()
				_ = events.Publish(ctx, event.Event{
					Name:   "mongo.command.succeeded",
					Source: "rawmongo",
					Metadata: map[string]any{
						"command":     evt.CommandName,
						"database":    evt.Database,
						"address":     evt.ConnectionAddr,
						"duration_ms": float64(evt.Duration.Microseconds()) / 1000.0,
						"redacted":    evt.Redacted,
					},
				})
			},
			Failed: func(ctx context.Context, evt rawmongo.CommandEvent) {
				if prevCmdMon != nil && prevCmdMon.Failed != nil {
					prevCmdMon.Failed(ctx, evt)
				}
				if ctx == nil {
					ctx = context.Background()
				}
				metrics.Counter("rawgo_mongo_commands_failed_total").Inc()
				errMsg := ""
				if evt.Error != nil {
					errMsg = evt.Error.Error()
				}
				_ = events.Publish(ctx, event.Event{
					Name:   "mongo.command.failed",
					Source: "rawmongo",
					Metadata: map[string]any{
						"command":     evt.CommandName,
						"database":    evt.Database,
						"address":     evt.ConnectionAddr,
						"duration_ms": float64(evt.Duration.Microseconds()) / 1000.0,
						"error":       errMsg,
						"redacted":    evt.Redacted,
					},
				})
			},
		}
		prevPoolMon := mOpts.PoolMonitor
		mOpts.PoolMonitor = &rawmongo.PoolMonitor{
			Event: func(evt rawmongo.PoolEvent) {
				if prevPoolMon != nil && prevPoolMon.Event != nil {
					prevPoolMon.Event(evt)
				}
				metrics.Counter("rawgo_mongo_pool_events_total").Inc()
				_ = events.Publish(context.Background(), event.Event{
					Name:   "mongo.pool." + strings.ToLower(string(evt.Type)),
					Source: "rawmongo",
					Metadata: map[string]any{
						"type":          string(evt.Type),
						"address":       evt.Address,
						"connection_id": evt.ConnectionID,
						"reason":        evt.Reason,
					},
				})
			},
		}
		mc, merr := rawmongo.NewClient(mOpts)
		if merr != nil {
			_ = db.Close()
			return nil, merr
		}
		mongoClient = mc
		dbName := strings.TrimSpace(opts.MongoDatabase)
		if dbName == "" {
			if mOpts.DefaultDatabase != "" && mOpts.DefaultDatabase != "test" {
				dbName = mOpts.DefaultDatabase
			} else {
				dbName = cfg.String("MONGO_DB", "rawgo_app")
			}
		}
		mongoDB = mongoClient.Database(dbName)
		mongoMigrator = rawmongo.NewMigrator(mongoDB)
		health.Register("mongo", func(ctx context.Context) error {
			return mongoClient.Ping(ctx)
		})
	}

	// Cache & Redis Engine primitives composed via their supported public APIs
	cOpts := cache.Options{MaxCapacity: 5000}
	if opts.CacheOptions != nil {
		cOpts = *opts.CacheOptions
		if cOpts.MaxCapacity <= 0 {
			cOpts.MaxCapacity = 5000
		}
	}
	var cacheFileBackend *cache.FileBackend
	if opts.EnablePersistentFileCache {
		if len(cOpts.EncryptionKey) == 0 {
			if derivedKey, derr := security.DeriveKey(secretBytes, "rawgo-mvc-cache-aes256", 32); derr == nil {
				cOpts.EncryptionKey = derivedKey
			}
		}
		fb, ferr := cache.NewFileBackend(cache.FileBackendOptions{
			Path: filepath.Join(dataDir, "cache", "l2.rcdb"),
		})
		if ferr != nil {
			_ = db.Close()
			return nil, ferr
		}
		cacheFileBackend = fb
	}
	appCache, err := cache.NewChecked(cOpts)
	if err != nil {
		if cacheFileBackend != nil {
			_ = cacheFileBackend.Close()
		}
		_ = db.Close()
		return nil, err
	}
	if cacheFileBackend != nil {
		appCache.WithDistributedBackend(cacheFileBackend)
	}
	health.Register("cache", appCache.HealthCheck)

	redisEngine, err := cache.NewRedisEngine(cache.RedisOptions{
		AOFPath: filepath.Join(dataDir, "redis", "appendonly.aof"),
	})
	if err != nil {
		_ = db.Close()
		return nil, err
	}
	health.Register("redis", func(ctx context.Context) error {
		if res := redisEngine.Execute(ctx, "PING"); res.Str != "PONG" {
			return errors.New("redis engine ping failed")
		}
		return nil
	})
	if redisPoolActive {
		health.Register("redis_pool", redisPool.HealthCheck)
	}

	// Queue & Scheduler primitives (local WAL by default, or distributed SQL/Redis broker & fenced lease coordinator)
	qOpts := queue.Options{
		StoragePath:       filepath.Join(dataDir, "queue", "jobs.json"),
		MaxPending:        500,
		DefaultMaxRetries: 3,
		RetryBackoff:      25 * time.Millisecond,
		PollInterval:      20 * time.Millisecond,
	}
	if opts.QueueBroker != nil {
		qOpts.Broker = opts.QueueBroker
		qOpts.StoragePath = ""
	} else if opts.EnableRedisQueueBroker && redisPoolActive {
		qOpts.Broker = NewRedisQueueBroker(redisPool, "rawgo:queue:")
		qOpts.StoragePath = ""
	}
	jobQueue, err := queue.New(qOpts)
	if err != nil {
		_ = db.Close()
		return nil, err
	}
	var schedLeaseCoord scheduler.LeaseCoordinator
	if opts.SchedulerLeaseCoordinator != nil {
		schedLeaseCoord = opts.SchedulerLeaseCoordinator
	} else if opts.EnableRedisSchedulerLeases && redisPoolActive {
		schedLeaseCoord = NewRedisSchedulerLeaseCoordinator(redisPool, cfg.String("APP_NAME", ""))
	}
	appScheduler, err := scheduler.New(scheduler.Options{
		DefaultTimeZone:  cfg.String("APP_TIMEZONE", "UTC"),
		Dispatcher:       NewQueueDispatcher(jobQueue),
		LeaseCoordinator: schedLeaseCoord,
	})
	if err != nil {
		_ = db.Close()
		return nil, err
	}

	// Storage primitive
	maxUpload, _ := cfg.Int("MAX_UPLOAD_BYTES", 5<<20)
	fileStorage, err := storage.New(storage.Options{
		RootDir:     filepath.Join(dataDir, "uploads"),
		MaxFileSize: int64(maxUpload),
	})
	if err != nil {
		_ = db.Close()
		return nil, err
	}

	// Mail primitive
	mailer := mail.NewSMTPClient(mail.SMTPOptions{
		Addr: cfg.String("SMTP_ADDR", "127.0.0.1:2525"),
	})

	var appRef *App

	// Realtime SSE Broker primitive
	rtBroker := realtime.NewBroker(realtime.Options{
		Authorize: func(r *http.Request, topic string) error {
			if appRef != nil {
				if err := appRef.AuthorizeRealtimeTopic(r.Context(), topic, false); err != nil {
					if strings.Contains(err.Error(), "unauthenticated") {
						return err
					}
					return realtime.ErrUnauthorizedTopic
				}
				return nil
			}
			p, ok := security.PrincipalFromContext(r.Context())
			if !ok {
				return errors.New("unauthenticated")
			}
			if strings.HasPrefix(topic, "user:") {
				wantID := strings.TrimPrefix(topic, "user:")
				if p.ID != wantID && !p.HasRole("admin") {
					return realtime.ErrUnauthorizedTopic
				}
			}
			if topic == "admin" && !p.HasRole("admin") {
				return realtime.ErrUnauthorizedTopic
			}
			return nil
		},
		ClientBuffer:             32,
		ReplayCapacity:           128,
		MaxClients:               256,
		DisconnectOnSlowConsumer: true,
	})

	// Notifications primitive wired to Mail and Realtime SSE channels via public APIs
	notifier, err := notify.NewDispatcher(notify.Options{
		StoragePath:  filepath.Join(dataDir, "notify", "inbox.json"),
		MaxAttempts:  2,
		RetryBackoff: 10 * time.Millisecond,
	})
	if err != nil {
		_ = db.Close()
		return nil, err
	}
	fromAddr := cfg.String("SMTP_FROM", "noreply@rawgo.local")
	notifier.RegisterChannel(notify.ChannelFunc{
		ChannelName: "mail",
		Fn: func(ctx context.Context, n notify.Notification) error {
			if strings.TrimSpace(n.RecipientAddress) == "" {
				return errors.New("recipient email address is required for mail channel")
			}
			return mailer.Send(ctx, mail.Message{
				From:     fromAddr,
				To:       []string{n.RecipientAddress},
				Subject:  n.Title,
				TextBody: n.Body,
			})
		},
	})
	notifier.RegisterChannel(notify.ChannelFunc{
		ChannelName: "realtime",
		Fn: func(ctx context.Context, n notify.Notification) error {
			_, err := rtBroker.Publish("user:"+n.RecipientID, "notification", map[string]string{
				"id":       n.ID,
				"title":    n.Title,
				"body":     n.Body,
				"category": n.Category,
			})
			return err
		},
	})
	notifier.RegisterChannel(notify.NewWebhookChannel(secretBytes, 5*time.Second))

	// Router & View Engine primitives
	routerReqsCounter := metrics.Counter("rawgo_router_requests_total")
	routerErrsCounter := metrics.Counter("rawgo_router_errors_total")
	rt := router.New(router.Options{
		MaxBodyBytes:           int64(maxUpload) + (1 << 20),
		EnableMethodSpoofing:   true,
		RecordMatchedRouteInfo: true,
		Observer: func(ev router.RouteEvent) {
			routerReqsCounter.Inc()
			if ev.Status >= 500 || ev.Outcome == router.OutcomePanicked {
				routerErrsCounter.Inc()
			}
		},
	})
	assets := view.NewAssetManager("/assets")
	extraFuncs := make(template.FuncMap)
	extraFuncs["route"] = func(name string, kv ...string) string {
		u, err := rt.URL(name, kv...)
		if err != nil {
			return "#"
		}
		return u
	}
	extraFuncs["pwaHead"] = func(nonce ...string) template.HTML {
		if appRef == nil || appRef.PWA == nil {
			return ""
		}
		n := ""
		if len(nonce) > 0 {
			n = nonce[0]
		}
		return template.HTML(appRef.PWA.HeadHTML(n))
	}
	extraFuncs["pwaStatusWidget"] = func() template.HTML {
		if appRef == nil || appRef.PWA == nil {
			return ""
		}
		return template.HTML(appRef.PWA.StatusWidgetHTML())
	}
	registerSupportTemplateFuncs(extraFuncs)
	registerHelpersTemplateFuncs(extraFuncs)
	registerAssetTemplateFuncs(extraFuncs, &appRef)
	registerJSTemplateFuncs(extraFuncs)
	registerHTMLTemplateFuncs(extraFuncs)
	registerHighlightTemplateFuncs(extraFuncs, &appRef)
	registerValidationTemplateFuncs(extraFuncs, &appRef)
	registerIsomorphicSubsystemsTemplateFuncs(extraFuncs, &appRef)
	registerI18nTemplateFuncs(extraFuncs, &appRef)
	registerFeatureTemplateFuncs(extraFuncs, &appRef)
	registerImageTemplateFuncs(extraFuncs)
	extraFuncs["rawgoFrontendImportMap"] = func(prefix ...string) template.HTML {
		p := "/_frontend"
		if len(prefix) > 0 && strings.TrimSpace(prefix[0]) != "" {
			p = prefix[0]
		}
		return view.FrontendImportMap(p)
	}
	extraFuncs["rawgoUniversalViewScripts"] = func(desc view.UniversalViewDescriptor, state map[string]any) (template.HTML, error) {
		return view.RenderUniversalViewScripts(desc, state)
	}
	extraFuncs["rawgoUniversalText"] = func(id int, text string) template.HTML {
		return view.UniversalMarkerText(id, text)
	}
	extraFuncs["rawgoUniversalHTML"] = func(id int, trustedHTML template.HTML) template.HTML {
		return view.UniversalMarkerHTML(id, trustedHTML)
	}
	extraFuncs["rawgoViewArtifactScript"] = func(id, viewName string, state any, allowedKeys ...string) (template.HTML, error) {
		if appRef == nil || appRef.Views == nil {
			return "", nil
		}
		art, err := appRef.Views.BuildBrowserViewArtifact(viewName, state, allowedKeys...)
		if err != nil {
			return "", err
		}
		return view.RenderBrowserViewArtifactScript(id, art)
	}
	for k, v := range opts.TemplateFuncs {
		extraFuncs[k] = v
	}
	views := view.NewEngine(assets, extraFuncs)
	viewsDir := strings.TrimSpace(opts.ViewsDir)
	if viewsDir == "" {
		viewsDir = strings.TrimSpace(cfg.String("VIEWS_DIR", "resources/views"))
	}
	views.SetRoot(viewsDir)
	views.SetDevReload(!strings.EqualFold(cfg.String("APP_ENV", "development"), "production"))

	liveKey, err := security.DeriveKey(secretBytes, "rawgo-mvc-live-snapshot", 32)
	if err != nil {
		_ = db.Close()
		return nil, err
	}
	var prevLiveKeys [][]byte
	for _, ps := range prevSecretBytes {
		if pk, err := security.DeriveKey(ps, "rawgo-mvc-live-snapshot", 32); err == nil {
			prevLiveKeys = append(prevLiveKeys, pk)
		}
	}
	presenceHub := realtime.NewPresenceHub(cfg.String("CLUSTER_NODE_ID", "node-local"))
	liveHub, err := realtime.NewLiveHub(realtime.LiveOptions{
		Secret:          liveKey,
		PreviousSecrets: prevLiveKeys,
		Renderer: func(_ context.Context, viewOrSource string, data map[string]any) (string, error) {
			return views.RenderBladeFragment(viewOrSource, data)
		},
		QueryAdapter: newStoreLiveQueryAdapter(db),
		Presence:     presenceHub,
		AuthorizeRoom: func(r *http.Request, room string) error {
			if appRef == nil {
				if strings.HasPrefix(strings.TrimSpace(room), "inspector:") {
					return realtime.ErrUnauthorizedTopic
				}
				return nil
			}
			return appRef.AuthorizeLiveHubRoom(r.Context(), room)
		},
	})
	if err != nil {
		_ = db.Close()
		return nil, err
	}
	views.RegisterPartial("workspace_editor", MVCWorkspaceEditorBladeTemplate)
	views.SetLiveMounter(func(ctx context.Context, name string, props map[string]any) (string, error) {
		if appRef != nil && appRef.LiveEngine != nil && appRef.LiveEngine.HasComponent(name) {
			return appRef.mountLiveEngineComponentFromBlade(ctx, name, props)
		}
		return liveHub.MountHTML(ctx, name, props)
	})

	liveStore := &MVCLiveStore{}

	requireSecureWS, _ := cfg.Bool("LIVE_REQUIRE_WSS", false)
	if strings.EqualFold(cfg.String("APP_ENV", ""), "production") {
		requireSecureWS = true
	}

	// Standalone rawgo-live primitive (github.com/ericsonweah/rawgo/primitives/live) composed via its public API
	liveEngine, err := live.NewEngine(live.Config{
		Secret:           liveKey,
		PreviousSecrets:  prevLiveKeys,
		Endpoint:         "/_live",
		EncryptSnapshots: true,
		RequireSecureWS:  requireSecureWS,
		StateStore:       liveStore,
		ActionStore:      liveStore,
		ViewRenderer: func(_ context.Context, viewName string, data any) (live.HTML, error) {
			out, err := views.RenderBladeFragment(viewName, data)
			if err != nil {
				return "", err
			}
			if !strings.ContainsAny(viewName, "<@{") && strings.TrimSpace(out) == strings.TrimSpace(viewName) {
				return "", view.ErrTemplateNotFound
			}
			return live.HTML(out), nil
		},
		PrincipalExtractor: func(r *http.Request) live.Principal {
			if appRef != nil {
				return appRef.ExtractLivePrincipal(r)
			}
			var lp live.Principal
			if sess := session.FromContext(r.Context()); sess != nil {
				if !sess.Has("_live") {
					sess.Set("_live", "1")
				}
				lp.SessionID = sess.ID()
				lp.UserID = sess.UserID()
			}
			if sp, ok := security.PrincipalFromContext(r.Context()); ok && sp != nil {
				lp.UserID = sp.ID
				lp.Roles = sp.Roles
			}
			return lp
		},
		SessionValidator: func(ctx context.Context, p live.Principal) error {
			if appRef != nil {
				return appRef.ValidateLivePrincipal(ctx, p)
			}
			return nil
		},
		CSRFTokenProvider: func(_ http.ResponseWriter, r *http.Request) string {
			return security.CSRFTokenFromContext(r.Context())
		},
		CSRFVerifier: func(r *http.Request, token string) bool {
			expected := security.CSRFTokenFromContext(r.Context())
			if expected == "" && token != "" {
				return live.VerifyCSRF(liveKey, prevLiveKeys, "", token, 12*time.Hour, time.Now().UTC())
			}
			return csrf.VerifyTokens(expected, token)
		},
		RoomAuthorizer: func(ctx context.Context, p live.Principal, room string) error {
			if appRef != nil {
				return appRef.AuthorizeLiveRoom(ctx, p, room)
			}
			if strings.HasPrefix(room, "public:") {
				return nil
			}
			if strings.HasPrefix(room, "tenant:") {
				return live.AuthorizeWorkspaceRoom(p, room)
			}
			if p.UserID == "" {
				return errors.New("unauthenticated")
			}
			if strings.HasPrefix(room, "user:") && room != "user:"+p.UserID {
				for _, role := range p.Roles {
					if role == "admin" {
						return nil
					}
				}
				return errors.New("forbidden user room")
			}
			if room == "admin" {
				for _, role := range p.Roles {
					if role == "admin" {
						return nil
					}
				}
				return errors.New("admin role required")
			}
			return nil
		},
	})
	if err != nil {
		_ = db.Close()
		return nil, err
	}
	liveEngine.Register("workspace-editor", live.NewWorkspaceEditorFactory(liveStore, liveEngine))

	// Standalone rawgo-sdspa primitive (github.com/ericsonweah/rawgo/primitives/sdspa) composed via its public API
	sdspaEngine, err := sdspa.NewEngine(sdspa.Config{
		Endpoint:  "/_sdspa",
		EnableSSE: true,
		IsAuthenticated: func(r *http.Request) bool {
			if sp, ok := security.PrincipalFromContext(r.Context()); ok && sp != nil && sp.ID != "" {
				return true
			}
			if ap, ok := auth.PrincipalFromContext(r.Context()); ok && ap != nil && ap.AccountID != "" {
				return true
			}
			if sess := session.FromContext(r.Context()); sess != nil && sess.UserID() != "" {
				return true
			}
			return false
		},
		SessionEpochProvider: func(r *http.Request) string {
			if sp, ok := security.PrincipalFromContext(r.Context()); ok && sp != nil && sp.ID != "" {
				return "user:" + sp.ID
			}
			if ap, ok := auth.PrincipalFromContext(r.Context()); ok && ap != nil && ap.AccountID != "" {
				return "user:" + ap.AccountID
			}
			if sess := session.FromContext(r.Context()); sess != nil && sess.UserID() != "" {
				return "user:" + sess.UserID()
			}
			return "guest"
		},
		TopicAuthorizer: func(r *http.Request, topic string) error {
			if appRef != nil {
				return appRef.AuthorizeRealtimeTopic(r.Context(), topic, true)
			}
			if topic == "global" || strings.HasPrefix(topic, "public:") {
				return nil
			}
			return errors.New("unauthenticated")
		},
	})
	if err != nil {
		_ = db.Close()
		return nil, err
	}

	// Standalone rawgo-auth primitive (github.com/ericsonweah/rawgo/primitives/auth) composed via its public API
	var authHasher *auth.PasswordHasher
	if cfg.String("APP_ENV", "") == "production" {
		authHasher = auth.DefaultPasswordHasher()
	} else {
		authHasher = cachedTestAuthPasswordHasher()
	}
	authEncKey, err := security.DeriveKey(secretBytes, "rawgo-mvc-auth-mfa-secret", 32)
	if err != nil {
		_ = db.Close()
		return nil, err
	}
	authInbox := auth.NewMemoryChallengeInbox()
	authDeliverer := auth.ChallengeDelivererFunc(func(ctx context.Context, n auth.ChallengeNotification) error {
		_ = authInbox.DeliverChallenge(ctx, n)
		metrics.Counter("rawgo_auth_challenges_issued_total").Inc()
		meta := map[string]any{
			"id":         n.ID,
			"purpose":    string(n.Purpose),
			"account_id": n.AccountID,
			"tenant_id":  n.TenantID,
			"target":     n.Target,
		}
		_ = events.Publish(ctx, event.Event{
			Name:     "auth.challenge.issued",
			Source:   "auth",
			Payload:  meta,
			Metadata: meta,
		})
		return nil
	})
	var webAuthnOrigins []string
	for _, rawOrigin := range strings.Split(cfg.String("WEBAUTHN_ALLOWED_ORIGINS", ""), ",") {
		if trimmed := strings.TrimSpace(rawOrigin); trimmed != "" {
			webAuthnOrigins = append(webAuthnOrigins, trimmed)
		}
	}
	var webAuthnFormats []string
	for _, rawFmt := range strings.Split(cfg.String("WEBAUTHN_ALLOWED_ATTESTATION_FORMATS", ""), ",") {
		if trimmed := strings.TrimSpace(rawFmt); trimmed != "" {
			webAuthnFormats = append(webAuthnFormats, trimmed)
		}
	}
	var webAuthnAAGUIDs []string
	for _, rawAAGUID := range strings.Split(cfg.String("WEBAUTHN_ALLOWED_AAGUIDS", ""), ",") {
		if trimmed := strings.TrimSpace(rawAAGUID); trimmed != "" {
			webAuthnAAGUIDs = append(webAuthnAAGUIDs, trimmed)
		}
	}
	var webAuthnAttestationRoots *x509.CertPool
	if attCAPath := strings.TrimSpace(cfg.String("WEBAUTHN_TRUSTED_ATTESTATION_CA_FILE", "")); attCAPath != "" {
		pemBytes, readErr := os.ReadFile(attCAPath)
		if readErr != nil {
			_ = db.Close()
			return nil, fmt.Errorf("mvc/auth: read WEBAUTHN_TRUSTED_ATTESTATION_CA_FILE: %w", readErr)
		}
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(pemBytes) {
			_ = db.Close()
			return nil, errors.New("mvc/auth: WEBAUTHN_TRUSTED_ATTESTATION_CA_FILE contains no valid PEM certificates")
		}
		webAuthnAttestationRoots = pool
	}
	webAuthnRequireAttestation, _ := cfg.Bool("WEBAUTHN_REQUIRE_ATTESTATION", false)
	requireEmailVerify, _ := cfg.Bool("AUTH_REQUIRE_EMAIL_VERIFICATION", false)
	authSvc, err := auth.NewAuthenticator(auth.Config{
		Store:                    auth.NewMemoryStore(),
		Hasher:                   authHasher,
		Deliverer:                authDeliverer,
		EncryptionKey:            authEncKey,
		RequireEmailVerification: requireEmailVerify,
		TOTP: auth.TOTPConfig{
			Issuer:            cfg.String("APP_NAME", "RawGo"),
			Digits:            6,
			Period:            30,
			SkewSteps:         1,
			RecoveryCodeCount: 8,
		},
		WebAuthn: auth.WebAuthnConfig{
			RPID:                      cfg.String("WEBAUTHN_RP_ID", "localhost"),
			RPDisplayName:             cfg.String("APP_NAME", "RawGo"),
			AllowedOrigins:            webAuthnOrigins,
			AttestationConveyance:     strings.TrimSpace(cfg.String("WEBAUTHN_ATTESTATION_CONVEYANCE", "")),
			RequireAttestation:        webAuthnRequireAttestation,
			AllowedAttestationFormats: webAuthnFormats,
			TrustedAttestationRoots:   webAuthnAttestationRoots,
			AllowedAAGUIDs:            webAuthnAAGUIDs,
		},
	})
	if err != nil {
		_ = db.Close()
		return nil, err
	}
	authGate := auth.NewGate()
	authGate.GrantRolePermissions("admin", "*")

	// Standalone rawgo-access primitive (github.com/ericsonweah/rawgo/primitives/access) composed via its public API
	var accessStore access.Store
	var accessFileStore *access.FileStore
	if strings.TrimSpace(dataDir) != "" {
		fsStore, ferr := access.OpenFileStore(filepath.Join(dataDir, "access", "policies.json"))
		if ferr != nil {
			_ = db.Close()
			return nil, ferr
		}
		accessStore = fsStore
		accessFileStore = fsStore
	} else {
		accessStore = access.NewMemoryStore()
	}
	accessEngine := access.NewEngine(access.Config{
		Store:          accessStore,
		SuperAdminRole: "admin",
		EnableCache:    true,
		CacheTTL:       5 * time.Minute,
		AuditHook: func(ctx context.Context, dec access.Decision) {
			if ctx == nil {
				ctx = context.Background()
			}
			metrics.Counter("rawgo_access_decisions_total").Inc()
			if !dec.Allowed {
				metrics.Counter("rawgo_access_denied_total").Inc()
			}
			meta := map[string]any{
				"allowed":       dec.Allowed,
				"effect":        string(dec.Effect),
				"reason":        string(dec.Reason),
				"matched_rule":  dec.MatchedRule,
				"subject_id":    dec.SubjectID,
				"action":        dec.Action,
				"resource_type": dec.ResourceType,
				"resource_id":   dec.ResourceID,
				"tenant_id":     dec.TenantID,
				"scope":         dec.Scope,
				"cached":        dec.Cached,
				"policy_epoch":  dec.PolicyEpoch,
			}
			_ = events.Publish(ctx, event.Event{
				Name:     "access.decision",
				Source:   "access",
				Payload:  meta,
				Metadata: meta,
			})
		},
	})
	accessGuard := access.NewOperationGuard(accessEngine)

	// Standalone rawgo-faker primitive (github.com/ericsonweah/rawgo/primitives/faker) composed via its public API
	fakerCfg := faker.DefaultConfig()
	if opts.FakerConfig != nil {
		fakerCfg = *opts.FakerConfig
	}
	appFaker := faker.NewWithConfig(fakerCfg)

	app := &App{
		DotEnv:                 loadedEnv,
		DotEnvApplied:          appliedEnv,
		Config:                 cfg,
		DataDir:                dataDir,
		ViewsDir:               viewsDir,
		Logger:                 logger,
		Metrics:                metrics,
		Health:                 health,
		Hasher:                 hasher,
		Passwords:              passwords,
		KeyHierarchy:           keyHierarchy,
		WebhookSigner:          webhookSigner,
		TokenSigner:            signer,
		JWT:                    jwtMgr,
		JWTService:             rawJWTService,
		JWTKeyRing:             rawJWTKeyRing,
		JWTRevocations:         rawJWTRevocations,
		JWTReuseDetector:       rawJWTReuseDetector,
		AESCipher:              aesCipher,
		TOTP:                   totp,
		CSRF:                   csrf,
		RateLimiter:            limiter,
		Gate:                   gate,
		Access:                 accessEngine,
		AccessStore:            accessStore,
		AccessFileStore:        accessFileStore,
		AccessGuard:            accessGuard,
		Faker:                  appFaker,
		Auth:                   authSvc,
		AuthGate:               authGate,
		AuthInbox:              authInbox,
		Sessions:               sessMgr,
		Router:                 rt,
		DB:                     db,
		Seeders:                store.NewSeederRunner(db),
		MongoClient:            mongoClient,
		MongoDB:                mongoDB,
		MongoMigrator:          mongoMigrator,
		Cache:                  appCache,
		Redis:                  redisEngine,
		RedisPool:              redisPool,
		Assets:                 assets,
		HighlightOptions:       opts.HighlightOptions,
		Views:                  views,
		SDSPA:                  sdspaEngine,
		Queue:                  jobQueue,
		Scheduler:              appScheduler,
		Events:                 events,
		Realtime:               rtBroker,
		Presence:               presenceHub,
		Live:                   liveHub,
		LiveEngine:             liveEngine,
		LiveStore:              liveStore,
		Mailer:                 mailer,
		Notifications:          notifier,
		Notifier:               notifier,
		Storage:                fileStorage,
		principalResolver:      opts.PrincipalResolver,
		operations:             make(map[string]OperationFunc),
		redisPoolActive:        redisPoolActive,
		enableRedisCacheTier:   opts.EnableRedisCacheTier,
		cacheFileBackend:       cacheFileBackend,
		mongoActive:            mongoActive,
		disableAutoVaultUnseal: opts.DisableAutoVaultUnseal,
		CPUBudget:              rawunified.NewCPUExecutionBudget(rawunified.DefaultCPUExecutionConfig()),
		eventMetricLimiter:     event.NewTopicMetricsLimiter(512),
		logWriter:              opts.LogWriter,
	}
	appRef = app
	app.AuthBridge = NewMVCSessionBridge(sessMgr)
	if initLiveStore, err := NewMVCLiveStore(app); err != nil {
		_ = db.Close()
		return nil, err
	} else {
		liveStore.app = initLiveStore.app
	}
	app.configureStorageIntegration()
	if err := app.configureMailIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureMicroserviceIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configurePhoneIntegration(secretBytes); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureMonitorIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureValidatorIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	app.configureSupportIntegration()
	app.configureHelpersIntegration()
	if err := app.configureCICDIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureHTTPIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureTCPIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureUDPIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureWSIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	app.configureTelemetryIntegration()
	if err := app.configureCryptoIntegration(secretBytes, prevSecretBytes); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureAnalyticsIntegration(opts.EnablePersistentAnalytics); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureAIIntegration(opts.AIConfig); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureUnifiedIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	app.configureRoutesIntegration()
	if err := initSecuritySubsystem(app, secretBytes, prevSecretBytes, rateLimit); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configurePaymentIntegration([][]byte{secretBytes}, prevSecretBytes); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configurePMIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureConsoleIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureDiscoveryIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureJournalIntegration(opts.JournalOptions); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureLoggerIntegration(opts.LoggerConfig); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureReconcileIntegration(opts.ReconcileConfig); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureConcurrencyIntegration(opts.ConcurrencyConfig, opts.ConcurrencyBudgetConfig); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureResilienceIntegration(opts.ResilienceConfig); err != nil {
		_ = db.Close()
		return nil, err
	}
	app.configureSchedulerIntegration()
	if err := app.configureRPCIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureProxyIntegration(opts.ProxyConfig); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureNotificationIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	appRef = app
	if err := app.configurePushIntegration(secretBytes, prevSecretBytes); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configurePWAIntegration(opts.PWAConfig, secretBytes); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureSQLIntegration(opts.SQLConfig); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureJSIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureCSSIntegration(opts.CSSOptions); err != nil {
		_ = db.Close()
		return nil, err
	}
	app.configureHTMLIntegration()
	app.configureMIMEIntegration()
	app.configureColorsIntegration()
	app.configureHighlightIntegration()
	if err := app.configureEditorIntegration(opts.EditorConfig); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureSearchIntegration(opts.SearchOptions, opts.EnablePersistentSearch); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureI18nIntegration(opts.DefaultLocale); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureFeatureIntegration(opts.EnablePersistentFeatures); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureVectorIntegration(opts.VectorOptions, opts.EnablePersistentVectors); err != nil {
		_ = db.Close()
		return nil, err
	}
	app.configurePDFIntegration(opts.PDFOptions)
	app.configureImageIntegration(opts.ImageOptions)
	if err := app.configureGraphQLIntegration(opts.GraphQLOptions); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureClusterIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureIsomorphicEventsAndData(secretBytes); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureIsomorphicSubsystems(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureAssetsIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureCDCOutboxIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureSagaIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureGeoIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	app.wireTelemetryAndMonitorIntegration()
	app.configureInspectorIntegration()
	if err := app.configureReBACIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureCEPIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureWorkflowIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	app.configureRGColAndIPCIntegration()
	if err := app.configureWasmIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureChaosIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureRaftIntegration(opts); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureHybridRAGIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureOTLPAndProfilerIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureLSMIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureStreamIntegration(opts); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configurePolicyIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureMeshIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureGraphIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureCRDTIntegration(opts); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureWAFIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureDeployIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureTSDBIntegration(opts); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureActorIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureVCSIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureVaultIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureOLAPIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureServiceMeshIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureEventSourcingIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureSolverIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureTensorIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureWebRTCIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureLedgerIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureAnalyzerIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureRoaringIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureQUICIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configurePrivacyIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureFormulaIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configurePQCIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureSketchIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureTwoPCIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureWireIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureParquetIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureSTMIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureZKPIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureShardingIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureErasureIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureBFTIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureCDCDedupIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configurePetriIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureFHEIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureDatalogIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureAnomalyIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureWASIIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureMPCIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureSpatialIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureSimIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureFMIndexIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureBDDIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureDSPIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureAutomataIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureGossipIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configurePGMIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureOptIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureWaveletIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureORAMIntegration(secretBytes); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureTDAIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureMechanismIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureEntropyIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureParetoIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureCASIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureQuantumIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureSessionTypeIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureCausalIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureAbsInterpIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureODEIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureNetCalcIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureSuccinctIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureOTIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureFountainIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureEGraphIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureDKGIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureProcessMineIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureSDEIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureGameTheoryIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureCSAIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureControlIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureIPAIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureSpectralIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureMTLIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureInfoGeoIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureVASSIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureReedSolomonIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureOrderBookIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureLatticeIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureProvenanceIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureQueueingIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureDelaunayIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureFCAIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureEVTIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureTuckerIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureTimedAutoIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureGPIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureMatroidIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureUkkonenIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureShapleyIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureCopulaIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureTreewidthIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureMatchingIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureTropicalIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureErgodicIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureChordalIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureKalmanSmoothIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureKolmogorovIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureLBMIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureTutteIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureParticleFilterIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureAhoIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureFEMIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureAuctionIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureChangepointIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureHypergraphIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureGrobnerIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureBeliefIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureMinCostFlowIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureWaveEqIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureCDCLIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureBaumWelchIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureMultigridIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureLyapunovIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configurePushRelabelIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureICAIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureEarleyIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureFVMIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureChristofidesIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureNystromIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureKripkeIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureBEMIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureGomoryHuIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureCCAIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureCYKIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureSPHIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureStoerWagnerIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureNMFIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureLR1Integration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureEikonalIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureHopcroftIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureADMMIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureDominatorIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureVortexIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureAngluinIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureSinkhornIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configurePeggerIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureDMDIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureKargerIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureRPCAIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureGlushkovIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureRK45Integration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureBlossomIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureFrankWolfeIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureBWTIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureSymplecticIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureTarjanIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureLBFGSIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureLZ77Integration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureChebyshevIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureDinicIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureLanczosIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureKnuthBendixIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureWENOIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureJohnsonIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureArnoldiIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureArithCodeIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureBDFIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureVoronoiIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureRiccatiIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureChowLiuIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureMCTSIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureNexosIntegration(secretBytes); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureIAMIntegration(secretBytes); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureComplianceIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureSBOMIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureDisruptorIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureSchemaRegIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureGeoDBIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureChuLiuIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureMehrotraIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureBuchiIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureLDPCIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureSuurballeIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureBiCGSTABIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureMyersDiffIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureRadauIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureHopcroftKarpIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureFISTAIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureSAISIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureRosenbrockIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureYenIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureCMAESIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureManacherIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureDIRKIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureNetworkSimplexIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureTrustRegionIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureLyndonIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureIMEXIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureVF2Integration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configurePadeIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configurePDRIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configurePolarIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureDLXIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureBroydenIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureSMTIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureEpistemicAIIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureQuantRiskIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureSciCompIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureNTTIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureGomoryIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureSQPIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureBitapIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureRKCIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureBendersIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureLOBPCGIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureRePairIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureETDRK4Integration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configurePlanarityIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureSDPIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureFSTIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureDGIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureSQLiteIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureMCPIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureLSPIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureBronKerboschIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configurePDHGIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureBCHIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureFMMIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureSylvesterIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureGentzenIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureGaussQuadIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configurePararealIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	app.wireMandatoryAuditSink()
	if err := app.configureHybridOutboxIntegration(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureAuthOAuthAdminIntegration(secretBytes); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureAdminPanelIntegration(secretBytes, opts); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureIncrement10AndWave5Integration(secretBytes); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureIncrement11AndWave6Integration(secretBytes); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureIncrement12AndWave7Integration(secretBytes); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureIncrement13AndWave8Integration(secretBytes); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureIncrement14AndWave9Integration(secretBytes); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := app.configureIncrement16AndWave10Integration(secretBytes); err != nil {
		_ = db.Close()
		return nil, err
	}
	notifier.RegisterChannel(notify.ChannelFunc{
		ChannelName: "mail",
		Fn: func(ctx context.Context, n notify.Notification) error {
			if strings.TrimSpace(n.RecipientAddress) == "" {
				return errors.New("recipient email address is required for mail channel")
			}
			mdSrc := strings.TrimSpace(n.MarkdownBody)
			if mdSrc == "" {
				mdSrc = n.Body
			}
			if strings.TrimSpace(n.ActionURL) != "" {
				mdSrc += "\n\n[Open link](" + strings.TrimSpace(n.ActionURL) + ")"
			}
			msg, err := mail.ComposeMarkdownMessage(mail.Message{
				From:    fromAddr,
				To:      []string{n.RecipientAddress},
				Subject: n.Title,
			}, mdSrc, nil)
			if err != nil {
				return err
			}
			if app.MailQueue != nil {
				_, err = app.EnqueueMail(ctx, msg)
				if err != nil {
					return err
				}
				if !app.IsStarted() {
					_ = app.MailQueue.ProcessOne(ctx)
				}
				return nil
			}
			return app.Mailer.Send(ctx, msg)
		},
	})

	app.wireEventDrivenTelemetry()

	// Assemble standard MVC middleware stack on Router
	if app.Chaos != nil && app.Chaos.Engine != nil {
		rt.Use(app.Chaos.Engine.HTTPMiddleware)
	}
	rt.Use(app.telemetryHTTPMiddleware)
	rt.Use(observe.HTTPMiddleware(logger, metrics))
	if app.Monitor != nil {
		rt.Use(app.Monitor.HTTPMiddleware(monitor.HTTPMiddlewareOptions{SLOName: "http_availability"}))
	}
	defaultCSP := "default-src 'self'; script-src 'self' " + view.ReactiveImportMapCSPHash("/reactive") + " " + view.FrontendImportMapCSPHash("/_frontend") + " " + rawgoJSImportMapCSPHash() + "; style-src 'self' 'unsafe-inline'; img-src 'self' data:; connect-src 'self' ws: wss:; frame-ancestors 'none'; base-uri 'self'; form-action 'self'"
	rt.Use(security.SecurityHeadersMiddleware(security.SecurityHeadersOptions{
		ContentSecurityPolicy: defaultCSP,
	}))
	if opts.EnableRateLimit {
		rt.Use(limiter.Middleware)
	}
	rt.Use(sessMgr.Middleware)
	rt.Use(app.sessionAndBearerAuthMiddleware)
	rt.Use(func(next http.Handler) http.Handler {
		csrfHandler := csrf.Middleware(next)
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			hasAuthSession := false
			if sess := session.FromContext(r.Context()); sess != nil && sess.UserID() != "" {
				hasAuthSession = true
			}
			// Session-authenticated requests carry ambient browser credentials and must NEVER bypass CSRF,
			// except when delegated to app.AdminPanel which enforces its own session-bound CSRF token.
			if !hasAuthSession {
				if r.Context().Value(verifiedRequestTokenKey{}) == true {
					next.ServeHTTP(w, r)
					return
				}
				if isStandardsNonSessionProtocolPath(r) {
					next.ServeHTTP(w, r)
					return
				}
				if strings.HasPrefix(r.URL.Path, "/webhooks/") || strings.HasPrefix(r.URL.Path, "/api/webhooks/") {
					if r.Header.Get(DefaultWebhookHeader) != "" {
						if _, err := app.VerifyWebhookRequest(r, DefaultWebhookHeader, time.Now().UTC()); err == nil {
							next.ServeHTTP(w, r)
							return
						}
						http.Error(w, "invalid webhook signature", http.StatusUnauthorized)
						return
					}
					if r.Header.Get("X-Payment-Signature") != "" || r.Header.Get("Stripe-Signature") != "" || r.Header.Get("X-PayPal-Signature") != "" {
						next.ServeHTTP(w, r)
						return
					}
				}
			}
			if (r.URL.Path == "/admin" || (strings.HasPrefix(r.URL.Path, "/admin/") && !strings.HasPrefix(r.URL.Path, "/admin/api/resources"))) && app.AdminPanel != nil {
				next.ServeHTTP(w, r)
				return
			}
			csrfHandler.ServeHTTP(w, r)
		})
	})
	rt.Use(app.builtInEndpointAuthMiddleware)
	rt.Use(sdspaEngine.Wrap)
	if app.PWA != nil {
		rt.Use(app.PWA.Wrap)
	}

	// Register standard MVC middleware aliases & groups via rawgo-routes public API
	app.configureMVCRoutingDefaults()
	rt.AliasMiddleware("cache", appCache.HTTPMiddleware(cache.HTTPCacheOptions{TTL: time.Minute}))

	// Mount built-in static assets (compositing rawgo-assets Server + legacy view.AssetManager), @rawgo/reactive and @rawgo/frontend ESM runtimes, health probe, metrics, SSE stream, rawgo-sdspa, and rawgo-live endpoints
	rt.Mount("/assets", app.newCompositeAssetsHandler(assets))
	if reactiveDir := resolveReactiveDir(opts.ReactiveDir); reactiveDir != "" {
		rt.Mount("/reactive", view.NewModuleDirHandler(reactiveDir, "/reactive"))
	}
	if frontendDir := resolveFrontendDir(opts.FrontendDir); frontendDir != "" {
		app.FrontendDir = frontendDir
		rt.Mount("/_frontend", view.NewModuleDirHandler(frontendDir, "/_frontend"))
	}
	rt.Handle(http.MethodGet, "/healthz", health.Handler()).Name("system.health")
	if app.Monitor != nil {
		rt.Handle(http.MethodGet, "/livez", app.Monitor.Health.Handler(monitor.ProbeKindLiveness, false)).Name("system.livez")
		rt.Handle(http.MethodGet, "/readyz", app.Monitor.Health.Handler(monitor.ProbeKindReadiness, false)).Name("system.readyz")
		rt.Handle(http.MethodGet, "/_monitor", app.Monitor.DashboardHandler(), security.RequireAuthMiddleware("/login")).Name("system.monitor")
	}
	if app.CICD != nil {
		rt.Handle(http.MethodGet, "/_cicd", app.CICD.DashboardHandler(), security.RequireAuthMiddleware("/login")).Name("system.cicd")
	}
	rt.Handle(http.MethodGet, "/.well-known/jwks.json", app.combinedJWKSHandler(jwtMgr.JWKSHandler())).Name("system.jwks")
	rt.Handle(http.MethodGet, "/metrics", metrics.Handler(), security.RequireAuthMiddleware("/login")).Name("system.metrics")
	rt.Handle(http.MethodGet, "/events/stream", rtBroker).Name("realtime.stream")
	rt.Handle(http.MethodGet, "/ws/live", liveHub).Name("realtime.live")
	rt.Mount("/_sdspa", sdspaEngine)
	rt.Mount("/_live", liveEngine)
	rt.Handle(http.MethodGet, "/_view/manifest", views.ViewManifestHandler()).Name("view.manifest")
	rt.Mount("/_view/artifacts", views.BrowserArtifactHandler("/_view/artifacts"))

	app.registerTestOperations()
	app.sealBuiltInProtectedRoutes()
	if app.Events != nil {
		app.builtInInspectorEventSubs.Store(int64(app.Events.MatchingSubscriberCount("inspector.trace")))
	}

	return app, nil
}

func firstReqHeader(h http.Header, canonicalKey string) string {
	if vals := h[canonicalKey]; len(vals) > 0 {
		return vals[0]
	}
	return ""
}

func isStandardsNonSessionProtocolPath(r *http.Request) bool {
	if r == nil {
		return false
	}
	if r.Method == http.MethodConnect && r.ProtoMajor == 3 {
		return true
	}
	// RFC 9421 HTTP Message Signatures on non-session machine-to-machine requests
	if strings.TrimSpace(firstReqHeader(r.Header, "Signature")) != "" && strings.TrimSpace(firstReqHeader(r.Header, "Signature-Input")) != "" {
		return true
	}
	p := r.URL.Path
	switch p {
	case "/_mcp", "/scim/v2", "/ssf",
		"/.well-known/ssf-configuration", "/.well-known/sse-configuration",
		"/.well-known/pq-jwks.json", "/.well-known/openid-federation",
		"/oauth/token", "/oauth/revoke", "/oauth/introspect", "/oauth/par",
		"/oauth/device_authorization", "/oauth/bc-authorize", "/oauth/register",
		"/oauth/nonce", "/oauth/credential", "/oauth/batch_credential",
		"/oauth/deferred_credential", "/oauth/vp/request", "/oauth/vp/response",
		"/oauth/vp/result", "/oauth/userinfo":
		return true
	}
	return strings.HasPrefix(p, "/_mcp/") ||
		strings.HasPrefix(p, "/gnap/") ||
		strings.HasPrefix(p, "/scim/v2/") ||
		strings.HasPrefix(p, "/ssf/") ||
		strings.HasPrefix(p, "/federation/") ||
		strings.HasPrefix(p, "/oauth/vci/") ||
		strings.HasPrefix(p, "/oauth/ssf/")
}

func isPublicBuiltInRoutePattern(pattern string) bool {
	p := strings.TrimSpace(pattern)
	switch p {
	case "/healthz", "/livez", "/readyz",
		"/_view/manifest", "/ws/live", "/ws/v2", "/events/stream",
		"/_nexos/app", "/_nexos/static", "/_nexos/stream", "/_nexos/client",
		"/api/events/fabric", "/api/live/control-plane", "/api/live/control-plane/reconcile",
		"/api/ws/client-manifest", "/api/pwa/client-config", "/api/pwa/worker-message",
		"/api/push/vapid-public-key", "/api/highlight/isomorphic-tokens", "/api/sdspa/browser-config",
		"/api/auth/pqhybrid/public-key", "/api/iam/attestation/challenge", "/api/iam/attestation/verify",
		"/_mcp", "/scim/v2", "/ssf":
		return true
	}
	for _, pfx := range []string{
		"/assets", "/reactive", "/_frontend", "/_view/artifacts", "/_highlight/",
		"/_rawgo/admin/thumbs/", "/_sdspa", "/_live", "/admin", "/api/editor/",
		"/.well-known/", "/federation/", "/oauth/", "/gnap/",
		"/scim/v2/", "/ssf/", "/_mcp/", "/auth/",
		"/webhooks/", "/api/webhooks/",
	} {
		if p == strings.TrimSuffix(pfx, "/") || strings.HasPrefix(p, pfx) {
			return true
		}
	}
	return false
}

func (app *App) sealBuiltInProtectedRoutes() {
	if app == nil || app.Router == nil {
		return
	}
	protected := make(map[string]map[string]bool)
	for _, ri := range app.Router.Routes() {
		if isPublicBuiltInRoutePattern(ri.Pattern) {
			continue
		}
		byMethod := protected[ri.Method]
		if byMethod == nil {
			byMethod = make(map[string]bool)
			protected[ri.Method] = byMethod
		}
		byMethod[ri.Pattern] = true
	}
	app.builtInProtectedRoutes = protected
}

func (app *App) builtInEndpointAuthMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if app != nil && len(app.builtInProtectedRoutes) > 0 {
			matched, ok := router.MatchedRouteFromContext(r.Context())
			isProtected := false
			if ok {
				if byMethod := app.builtInProtectedRoutes[matched.Method]; byMethod != nil {
					isProtected = byMethod[matched.Pattern]
				}
			}
			if !isProtected && strings.HasPrefix(r.URL.Path, "/_rawgo/") && !strings.HasPrefix(r.URL.Path, "/_rawgo/admin/thumbs/") {
				isProtected = true
			}
			if isProtected {
				uid, _, _, _ := app.extractRealtimeIdentity(r.Context())
				if uid == "" {
					w.Header().Set("Content-Type", "application/json; charset=utf-8")
					w.WriteHeader(http.StatusUnauthorized)
					_, _ = w.Write([]byte(`{"error":"authentication required","code":"UNAUTHENTICATED"}`))
					return
				}
			}
		}
		next.ServeHTTP(w, r)
	})
}

func resolveReactiveDir(explicit string) string {
	candidates := []string{explicit, "frontend/reactive", "../frontend/reactive", "../../frontend/reactive", "../../../frontend/reactive"}
	for _, c := range candidates {
		if strings.TrimSpace(c) == "" {
			continue
		}
		if info, err := os.Stat(filepath.Join(c, "index.js")); err == nil && !info.IsDir() {
			if abs, err := filepath.Abs(c); err == nil {
				return abs
			}
			return c
		}
	}
	return ""
}

func resolveFrontendDir(explicit string) string {
	candidates := []string{explicit, "frontend", "../frontend", "../../frontend", "../../../frontend"}
	for _, c := range candidates {
		if strings.TrimSpace(c) == "" {
			continue
		}
		if info, err := os.Stat(filepath.Join(c, "index.js")); err == nil && !info.IsDir() {
			if abs, err := filepath.Abs(c); err == nil {
				return abs
			}
			return c
		}
	}
	return ""
}

var liveEnvRngPool = sync.Pool{
	New: func() any {
		var seed [32]byte
		_, _ = rand.Read(seed[:])
		return mathrand.NewChaCha8(seed)
	},
}

func newLiveEnvelopeID() string {
	rng := liveEnvRngPool.Get().(*mathrand.ChaCha8)
	v := rng.Uint64()
	liveEnvRngPool.Put(rng)
	const hexDigits = "0123456789abcdef"
	var out [21]byte
	copy(out[:5], "live_")
	for i := 0; i < 8; i++ {
		b := byte(v >> (56 - i*8))
		out[5+i*2] = hexDigits[b>>4]
		out[5+i*2+1] = hexDigits[b&0x0f]
	}
	return string(out[:])
}

// PublishLiveEnvelope publishes a @rawgo/reactive LiveProtocol v2 envelope to topic over the SSE broker,
// propagating the active W3C TraceID if present in ctx.
func (app *App) PublishLiveEnvelope(ctx context.Context, topic, eventType, componentID string, payload any) (int, error) {
	var traceID string
	if tc, ok := observe.TraceContextFromContext(ctx); ok {
		traceID = tc.TraceID
	}
	env := LiveEnvelope{
		Version:     2,
		ID:          newLiveEnvelopeID(),
		Type:        eventType,
		ComponentID: componentID,
		Timestamp:   time.Now().UTC().UnixMilli(),
		TraceID:     traceID,
		Payload:     payload,
	}
	return app.Realtime.Publish(topic, eventType, env)
}

// SetPrincipalResolver sets the function used by the authentication middleware to load
// a *security.Principal from a session UserID or signed Bearer token.
func (app *App) SetPrincipalResolver(fn PrincipalResolver) {
	app.principalResolver = fn
}

// ResolvePrincipal resolves a *security.Principal for the given userID using the
// configured PrincipalResolver callback. This allows both HTTP middleware and CLI
// commands / background operations to resolve principals through a single contract.
func (app *App) ResolvePrincipal(ctx context.Context, userID string) (*security.Principal, error) {
	if app.principalResolver == nil {
		return nil, errors.New("mvc: no principal resolver configured")
	}
	return app.principalResolver(ctx, strings.TrimSpace(userID))
}

// IsStarted reports whether Start(ctx) has been called and background workers/scheduler are active.
func (app *App) IsStarted() bool {
	app.lifecycleMu.Lock()
	defer app.lifecycleMu.Unlock()
	return app.started && !app.stopped
}

// IsStopped reports whether Shutdown(ctx) (or startup-failure cleanup) has closed the App.
func (app *App) IsStopped() bool {
	app.lifecycleMu.Lock()
	defer app.lifecycleMu.Unlock()
	return app.stopped
}

type verifiedRequestTokenKey struct{}

var boxedTrueTokenFlag any = true

type mvcVerifiedTokenCtx struct {
	context.Context
	principal security.Principal
}

func (c *mvcVerifiedTokenCtx) Value(key any) any {
	if key == (verifiedRequestTokenKey{}) {
		return boxedTrueTokenFlag
	}
	return c.Context.Value(key)
}

func (app *App) sessionAndBearerAuthMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origCtx := r.Context()
		ctx := origCtx

		var userID string
		var authPrincipal *auth.Principal
		var tokenScopes string
		var bearerTenant string
		var hasVerifiedReqToken bool

		if sess := session.FromContext(ctx); sess != nil {
			cand := sess.UserID()
			if app.isSessionAccountActive(ctx, sess, cand) {
				userID = cand
			}
		}
		if userID == "" && app.AuthBridge != nil {
			if bp, err := app.AuthBridge.LoadPrincipal(r); err == nil && bp != nil {
				authPrincipal = bp
				userID = bp.AccountID
				ctx = auth.WithPrincipal(ctx, bp)
			}
		}
		if userID == "" {
			authHeader := strings.TrimSpace(firstReqHeader(r.Header, "Authorization"))
			if len(authHeader) >= 7 && strings.EqualFold(authHeader[:7], "Bearer ") {
				tok := strings.TrimSpace(authHeader[7:])
				if strings.HasPrefix(tok, "rgo_live_") && app.Auth != nil {
					if patP, _, err := app.Auth.VerifyAPIKey(ctx, tok); err == nil && patP != nil {
						authPrincipal = patP
						userID = patP.AccountID
						tokenScopes = strings.Join(patP.Scopes, " ")
						bearerTenant = strings.TrimSpace(patP.TenantID)
						ctx = auth.WithPrincipal(ctx, patP)
						app.Metrics.Counter("rawgo_sanctum_pat_verified_total").Inc()
					}
				} else {
					dotCount := strings.Count(tok, ".")
					if dotCount == 2 {
						if app.OAuth2Server != nil {
							if oaP, claims, err := app.OAuth2Server.VerifyAccessTokenPrincipal(ctx, tok, "", "", nil); err == nil && claims != nil && (claims.Confirmation == nil || claims.Confirmation.JKT == "") {
								if oaP != nil {
									authPrincipal = oaP
									userID = oaP.AccountID
									ctx = auth.WithPrincipal(ctx, oaP)
								} else {
									userID = claims.Subject
								}
								ctx = auth.WithAccessTokenClaims(ctx, claims)
								tokenScopes = strings.TrimSpace(claims.Scope)
								bearerTenant = strings.TrimSpace(claims.TenantID)
								app.Metrics.Counter("rawgo_oauth2_token_verified_total").Inc()
							}
						}
						if userID == "" && app.JWTService != nil {
							if vt, err := app.JWTService.VerifyAccessToken(ctx, tok); err == nil {
								ctx = jwt.WithVerifiedClaims(ctx, vt)
								userID = vt.Registered.Subject
								app.Metrics.Counter("rawgo_jwt_verified_total").Inc()
							}
						}
						if userID == "" && app.JWT != nil {
							if jwtClaims, _, err := app.JWT.VerifyRegistered(tok); err == nil && jwtClaims.TokenUse != "refresh" {
								ctx = security.WithJWTClaims(ctx, jwtClaims)
								userID = jwtClaims.Subject
							}
						}
					} else if dotCount == 1 && app.TokenSigner != nil {
						if claims, err := app.TokenSigner.VerifyClaims(tok); err == nil {
							userID = claims.Subject
						}
					}
				}
			} else if len(authHeader) >= 5 && strings.EqualFold(authHeader[:5], "DPoP ") &&
				!strings.HasPrefix(r.URL.Path, "/oauth/") && app.OAuth2Server != nil {
				tok := strings.TrimSpace(authHeader[5:])
				if oaP, claims, err := app.OAuth2Server.VerifyAccessTokenPrincipal(ctx, tok, "", "", nil); err == nil &&
					claims != nil && claims.Confirmation != nil && claims.Confirmation.JKT != "" {
					if proof, pErr := app.OAuth2Server.VerifyRequestDPoP(r, auth.DPoPVerifyOptions{
						ExpectedAccessToken: tok,
						ExpectedJKT:         claims.Confirmation.JKT,
					}); pErr == nil && proof != nil {
						ctx = auth.WithAccessTokenClaims(ctx, claims)
						ctx = auth.WithDPoPProof(ctx, proof)
						if oaP != nil {
							oaP.Method = auth.MethodDPoP
							authPrincipal = oaP
							userID = oaP.AccountID
							ctx = auth.WithPrincipal(ctx, oaP)
						} else {
							userID = claims.Subject
						}
						tokenScopes = strings.TrimSpace(claims.Scope)
						bearerTenant = strings.TrimSpace(claims.TenantID)
						app.Metrics.Counter("rawgo_oauth2_dpop_verified_total").Inc()
					}
				}
			} else if (r.Method == http.MethodGet || r.Method == http.MethodHead) && app.TokenSigner != nil && r.URL.RawQuery != "" {
				if qTok := strings.TrimSpace(r.URL.Query().Get("access_token")); qTok != "" {
					if claims, err := app.TokenSigner.VerifyClaims(qTok); err == nil {
						userID = claims.Subject
					}
				}
			}
			hasVerifiedReqToken = userID != "" && ((len(authHeader) >= 7 && strings.EqualFold(authHeader[:7], "Bearer ")) || (len(authHeader) >= 5 && strings.EqualFold(authHeader[:5], "DPoP ")))
			if hasVerifiedReqToken && !(app.principalResolver == nil && authPrincipal == nil && app.Auth == nil && bearerTenant == "" && tokenScopes == "") {
				ctx = context.WithValue(ctx, verifiedRequestTokenKey{}, boxedTrueTokenFlag)
			}
		}

		var resolvedSecPrincipal *security.Principal
		var fusedBearerCtx *mvcVerifiedTokenCtx
		if userID != "" && app.principalResolver != nil {
			if p, err := app.principalResolver(ctx, userID); err == nil && p != nil {
				resolvedSecPrincipal = p
			}
		}
		if resolvedSecPrincipal == nil && authPrincipal != nil {
			attrs := map[string]string{}
			if authPrincipal.TenantID != "" {
				attrs["tenant_id"] = authPrincipal.TenantID
			}
			if tokenScopes != "" {
				attrs["token_scopes"] = tokenScopes
			}
			if authPrincipal.Attributes != nil && authPrincipal.Attributes["email_verified"] == "true" {
				attrs["email_verified"] = "true"
			}
			resolvedSecPrincipal = &security.Principal{
				ID:         authPrincipal.AccountID,
				Roles:      append([]string(nil), authPrincipal.Roles...),
				Attributes: attrs,
			}
		}
		if resolvedSecPrincipal == nil && userID != "" && app.Auth != nil {
			if acct, err := app.Auth.Store().GetAccountByID(ctx, userID); err == nil && acct != nil && acct.Status == auth.StatusActive {
				verified := acct.EmailVerified || !acct.EmailVerifiedAt.IsZero()
				if authPrincipal == nil {
					pAttrs := map[string]string{}
					if verified {
						pAttrs["email_verified"] = "true"
					}
					ap := &auth.Principal{
						AccountID:       acct.ID,
						TenantID:        acct.TenantID,
						Email:           acct.Email,
						Roles:           append([]string(nil), acct.Roles...),
						Permissions:     append([]string(nil), acct.Permissions...),
						SecurityEpoch:   acct.SecurityEpoch,
						AuthenticatedAt: time.Now().UTC(),
						Attributes:      pAttrs,
					}
					authPrincipal = ap
					ctx = auth.WithPrincipal(ctx, ap)
				}
				attrs := map[string]string{}
				if acct.TenantID != "" {
					attrs["tenant_id"] = acct.TenantID
				}
				if tokenScopes != "" {
					attrs["token_scopes"] = tokenScopes
				}
				if verified {
					attrs["email_verified"] = "true"
				}
				resolvedSecPrincipal = &security.Principal{
					ID:         acct.ID,
					Roles:      append([]string(nil), acct.Roles...),
					Attributes: attrs,
				}
			}
		}
		if resolvedSecPrincipal == nil && userID != "" && app.principalResolver == nil {
			if bearerTenant == "" && tokenScopes == "" {
				if hasVerifiedReqToken && ctx == origCtx {
					fusedBearerCtx = &mvcVerifiedTokenCtx{
						Context:   ctx,
						principal: security.Principal{ID: userID},
					}
					ctx = fusedBearerCtx
					resolvedSecPrincipal = &fusedBearerCtx.principal
				} else {
					resolvedSecPrincipal = &security.Principal{ID: userID}
				}
			} else {
				attrs := make(map[string]string, 2)
				if bearerTenant != "" {
					attrs["tenant_id"] = bearerTenant
				}
				if tokenScopes != "" {
					attrs["token_scopes"] = tokenScopes
				}
				resolvedSecPrincipal = &security.Principal{
					ID:         userID,
					Attributes: attrs,
				}
			}
		}
		if resolvedSecPrincipal != nil {
			if tokenScopes != "" {
				if resolvedSecPrincipal.Attributes == nil {
					resolvedSecPrincipal.Attributes = map[string]string{}
				}
				resolvedSecPrincipal.Attributes["token_scopes"] = tokenScopes
			}
			ctx = security.WithPrincipal(ctx, resolvedSecPrincipal)
		}

		// A request header can confirm tenant selection, never confer membership.
		// An outer middleware may bind a tenant after its own authorization check.
		tenantID := store.CurrentTenantID(ctx)
		if tenantID == "" && resolvedSecPrincipal != nil && len(resolvedSecPrincipal.Attributes) > 0 {
			tenantID = strings.TrimSpace(resolvedSecPrincipal.Attributes["tenant_id"])
		}
		if tenantID == "" && authPrincipal != nil {
			tenantID = strings.TrimSpace(authPrincipal.TenantID)
		}
		if tenantID == "" {
			tenantID = bearerTenant
		}
		if tenantID == "" && userID != "" {
			if sess := session.FromContext(ctx); sess != nil {
				tenantID = strings.TrimSpace(sess.Get("tenant_id"))
			}
		}
		if requested := strings.TrimSpace(firstReqHeader(r.Header, "X-Tenant-Id")); requested != "" && requested != tenantID {
			http.Error(w, "403 unauthorized tenant selection", http.StatusForbidden)
			return
		}
		if requested := strings.TrimSpace(firstReqHeader(r.Header, "X-Rawgo-Tenant")); requested != "" && requested != tenantID {
			http.Error(w, "403 unauthorized tenant selection", http.StatusForbidden)
			return
		}
		if tenantID != "" {
			ctx = store.WithTenant(ctx, tenantID)
			w.Header().Set("X-Tenant-ID", tenantID)
		}
		if ctx != origCtx {
			r = r.WithContext(ctx)
		}
		next.ServeHTTP(w, r)
	})
}

// RegisterMigrations registers versioned store migrations on the App.
func (app *App) RegisterMigrations(migrations ...store.Migration) error {
	m, err := store.NewMigrator(app.DB, migrations...)
	if err != nil {
		return err
	}
	app.Migrator = m
	return nil
}

// Schema returns a fluent Laravel-style SchemaBuilder bound to the App's durable store.
func (app *App) Schema() *store.SchemaBuilder {
	return app.DB.Schema()
}

// OpenSQL returns a standard library *sql.DB handle backed by the App's durable store.
func (app *App) OpenSQL() *sql.DB {
	return app.DB.OpenSQL()
}

// RedisClient returns an embedded *cache.RedisClient bound to the App's in-process RedisEngine.
func (app *App) RedisClient() *cache.RedisClient {
	return cache.NewEmbeddedRedisClient(app.Redis)
}

// CacheMiddleware returns a standard net/http response & ETag caching middleware backed by app.Cache.
func (app *App) CacheMiddleware(opts cache.HTTPCacheOptions) func(http.Handler) http.Handler {
	return app.Cache.HTTPMiddleware(opts)
}

// RegisterLive registers a server-side realtime LiveComponent factory by name for /ws/live.
func (app *App) RegisterLive(name string, factory realtime.LiveComponentFactory) {
	if app.Live != nil {
		app.Live.Register(name, factory)
	}
}

// RegisterLiveComponent registers a standalone rawgo-live component factory on app.LiveEngine (/_live).
func (app *App) RegisterLiveComponent(name string, factory live.Factory) {
	if app.LiveEngine != nil {
		app.LiveEngine.Register(name, factory)
	}
}

type mvcRegisteredOp struct {
	fn       OperationFunc
	spanName string
}

type mvcRegisteredTypedOp struct {
	fn       any
	spanName string
}

// TypedOperationFunc is a strongly-typed, zero-boxing transport-agnostic domain operation on mvc.App.
type TypedOperationFunc[In, Out any] func(ctx context.Context, app *App, input In) (Out, error)

func shouldRecordOperationChildSpan(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	if sc, ok := telemetry.SpanContextFromContext(ctx); ok && sc.IsValid() {
		return true
	}
	return telemetry.TracerFromContext(ctx) != nil
}

// RegisterOperation registers a reusable business operation by name so it can be called
// from HTTP controllers, CLI commands, and background queue jobs without duplication.
func (app *App) RegisterOperation(name string, fn OperationFunc) {
	clean := strings.TrimSpace(name)
	app.operationsMu.Lock()
	defer app.operationsMu.Unlock()
	if app.operations == nil {
		app.operations = make(map[string]OperationFunc)
	}
	if app.operationSpanNames == nil {
		app.operationSpanNames = make(map[string]string)
	}
	app.operations[clean] = fn
	app.operationSpanNames[clean] = "Operation " + clean
	snap := make(map[string]mvcRegisteredOp, len(app.operations))
	for k, v := range app.operations {
		snap[k] = mvcRegisteredOp{fn: v, spanName: app.operationSpanNames[k]}
	}
	app.operationsSnap.Store(&snap)
}

// RegisterTypedOperation registers a strongly-typed business operation on app so HTTP controllers,
// CLI commands, and background workers can invoke it via ExecuteTypedOperation without map[string]any
// heap boxing, while also registering a fallback OperationFunc entry for untyped callers.
func RegisterTypedOperation[In, Out any](app *App, name string, fn TypedOperationFunc[In, Out]) {
	if app == nil || fn == nil {
		return
	}
	clean := strings.TrimSpace(name)
	spanName := "Operation " + clean
	app.operationsMu.Lock()
	defer app.operationsMu.Unlock()
	if app.typedOperations == nil {
		app.typedOperations = make(map[string]any)
	}
	if app.operationSpanNames == nil {
		app.operationSpanNames = make(map[string]string)
	}
	app.typedOperations[clean] = fn
	app.operationSpanNames[clean] = spanName
	tsnap := make(map[string]mvcRegisteredTypedOp, len(app.typedOperations))
	for k, v := range app.typedOperations {
		tsnap[k] = mvcRegisteredTypedOp{fn: v, spanName: app.operationSpanNames[k]}
	}
	app.typedOpsSnap.Store(&tsnap)

	if app.operations == nil {
		app.operations = make(map[string]OperationFunc)
	}
	app.operations[clean] = func(ctx context.Context, a *App, raw map[string]any) (any, error) {
		var zeroIn In
		if raw != nil {
			if boxed, ok := raw["input"].(In); ok {
				return fn(ctx, a, boxed)
			}
			if asIn, ok := any(raw).(In); ok {
				return fn(ctx, a, asIn)
			}
		}
		return fn(ctx, a, zeroIn)
	}
	osnap := make(map[string]mvcRegisteredOp, len(app.operations))
	for k, v := range app.operations {
		osnap[k] = mvcRegisteredOp{fn: v, spanName: app.operationSpanNames[k]}
	}
	app.operationsSnap.Store(&osnap)
}

// ExecuteOperation invokes a registered business operation by name and emits
// an "operation.completed" or "operation.failed" telemetry event on app.Events.
func (app *App) ExecuteOperation(ctx context.Context, name string, input map[string]any) (any, error) {
	opName := trimSpaceFastMVC(name)
	var fn OperationFunc
	var spanName string
	var ok bool
	if snap := app.operationsSnap.Load(); snap != nil {
		if entry, found := (*snap)[opName]; found {
			fn = entry.fn
			spanName = entry.spanName
			ok = true
		}
	} else {
		app.operationsMu.RLock()
		fn, ok = app.operations[opName]
		spanName = app.operationSpanNames[opName]
		app.operationsMu.RUnlock()
	}
	if !ok {
		return nil, fmt.Errorf("mvc: unknown operation %q", name)
	}
	var opSpan *telemetry.Span
	if app.Telemetry != nil && shouldRecordOperationChildSpan(ctx) {
		if spanName == "" {
			spanName = "Operation " + opName
		}
		ctx, opSpan = app.Telemetry.StartWithConfig(ctx, spanName, telemetry.StartConfig{
			Kind:      telemetry.SpanKindInternal,
			Transport: "internal",
			Operation: opName,
			NodeID:    app.NodeID(),
		})
	}
	needPublish := app.hasBroadcastPatterns.Load() || app.Events.HasPublishObserver("operation.completed", 1)
	var start time.Time
	if needPublish {
		start = time.Now()
	}
	res, err := fn(ctx, app, input)
	if opSpan != nil {
		if err != nil {
			opSpan.RecordError(err)
		} else {
			opSpan.SetStatus(telemetry.StatusOK, "")
		}
		opSpan.End()
	}
	if err == nil && !needPublish {
		if rErr := app.Events.RecordUnmatchedFast(ctx); rErr == nil {
			if app.eventsPublishedCounter != nil {
				app.eventsPublishedCounter.Inc()
			}
			if app.opCompletedEventCounter != nil {
				app.opCompletedEventCounter.Inc()
			} else {
				app.incrementEventByNameCounter("operation.completed")
			}
		}
		return res, nil
	}
	evName := "operation.completed"
	if err != nil {
		evName = "operation.failed"
	}
	var durMS float64
	if !start.IsZero() {
		durMS = float64(time.Since(start).Microseconds()) / 1000.0
	}
	meta := map[string]any{
		"operation":   opName,
		"duration_ms": durMS,
	}
	if err != nil {
		meta["error"] = err.Error()
	}
	_ = app.Events.Publish(ctx, event.Event{
		Name:     evName,
		Source:   "mvc",
		Payload:  res,
		Metadata: meta,
	})
	return res, err
}

// ExecuteTypedOperation runs a strongly-typed operation registered via RegisterTypedOperation
// with zero map[string]any or interface boxing allocations on the fast path.
func ExecuteTypedOperation[In, Out any](ctx context.Context, app *App, name string, input In) (Out, error) {
	var zero Out
	if app == nil {
		return zero, errors.New("mvc: nil App")
	}
	opName := trimSpaceFastMVC(name)
	var rawFn any
	var spanName string
	var ok bool
	if tsnap := app.typedOpsSnap.Load(); tsnap != nil {
		if entry, found := (*tsnap)[opName]; found {
			rawFn = entry.fn
			spanName = entry.spanName
			ok = true
		}
	} else {
		app.operationsMu.RLock()
		rawFn, ok = app.typedOperations[opName]
		spanName = app.operationSpanNames[opName]
		app.operationsMu.RUnlock()
	}
	if !ok {
		return zero, fmt.Errorf("mvc: unknown typed operation %q", name)
	}
	fn, typeOK := rawFn.(TypedOperationFunc[In, Out])
	if !typeOK {
		return zero, fmt.Errorf("mvc: typed operation %q signature mismatch", name)
	}
	var opSpan *telemetry.Span
	if app.Telemetry != nil && shouldRecordOperationChildSpan(ctx) {
		if spanName == "" {
			spanName = "Operation " + opName
		}
		ctx, opSpan = app.Telemetry.StartWithConfig(ctx, spanName, telemetry.StartConfig{
			Kind:      telemetry.SpanKindInternal,
			Transport: "internal",
			Operation: opName,
			NodeID:    app.NodeID(),
		})
	}
	needPublish := app.hasBroadcastPatterns.Load() || app.Events.HasPublishObserver("operation.completed", 1)
	var start time.Time
	if needPublish {
		start = time.Now()
	}
	res, err := fn(ctx, app, input)
	if opSpan != nil {
		if err != nil {
			opSpan.RecordError(err)
		} else {
			opSpan.SetStatus(telemetry.StatusOK, "")
		}
		opSpan.End()
	}
	if err == nil && !needPublish {
		if rErr := app.Events.RecordUnmatchedFast(ctx); rErr == nil {
			if app.eventsPublishedCounter != nil {
				app.eventsPublishedCounter.Inc()
			}
			if app.opCompletedEventCounter != nil {
				app.opCompletedEventCounter.Inc()
			} else {
				app.incrementEventByNameCounter("operation.completed")
			}
		}
		return res, nil
	}
	evName := "operation.completed"
	if err != nil {
		evName = "operation.failed"
	}
	var durMS float64
	if !start.IsZero() {
		durMS = float64(time.Since(start).Microseconds()) / 1000.0
	}
	meta := map[string]any{
		"operation":   opName,
		"duration_ms": durMS,
	}
	if err != nil {
		meta["error"] = err.Error()
	}
	_ = app.Events.Publish(ctx, event.Event{
		Name:     evName,
		Source:   "mvc",
		Payload:  res,
		Metadata: meta,
	})
	return res, err
}

// EnableEventBroadcasting configures wildcard patterns (e.g. "incident.*", "deployment.*")
// that are automatically broadcast over both SSE (app.Realtime) and WebSocket (app.Live)
// whenever published on app.Events.
func (app *App) EnableEventBroadcasting(patterns ...string) {
	app.broadcastMu.Lock()
	defer app.broadcastMu.Unlock()
	for _, p := range patterns {
		if trimmed := strings.TrimSpace(p); trimmed != "" {
			app.broadcastPatterns = append(app.broadcastPatterns, trimmed)
			app.hasBroadcastPatterns.Store(true)
		}
	}
}

// PublishAfterCommit queues ev to be published to app.Events strictly after tx commits durably.
// If tx rolls back, ev is never published (Transactional Outbox guarantee).
func (app *App) PublishAfterCommit(ctx context.Context, tx *store.Tx, ev event.Event) {
	if tx == nil {
		_ = app.Events.Publish(ctx, ev)
		return
	}
	tx.AfterCommit(func(commitCtx context.Context) {
		_ = app.Events.Publish(commitCtx, ev)
	})
}

func (app *App) shouldBroadcastEvent(ev event.Event) bool {
	if ev.Broadcast {
		return true
	}
	if !app.hasBroadcastPatterns.Load() {
		return false
	}
	app.broadcastMu.RLock()
	defer app.broadcastMu.RUnlock()
	for _, pat := range app.broadcastPatterns {
		if event.MatchesTopic(pat, ev.Name) {
			return true
		}
	}
	return false
}

func (app *App) incrementEventByNameCounter(normName string) {
	if m := app.eventByNameCounters.Load(); m != nil {
		if c, ok := (*m)[normName]; ok {
			c.Inc()
			return
		}
	}
	c := app.Metrics.Counter(fmt.Sprintf("rawgo_events_by_name_total{event=%q}", normName))
	app.eventByNameCountersMu.Lock()
	cur := app.eventByNameCounters.Load()
	curLen := 0
	if cur != nil {
		if existing, ok := (*cur)[normName]; ok {
			app.eventByNameCountersMu.Unlock()
			existing.Inc()
			return
		}
		curLen = len(*cur)
	}
	if curLen < 4096 {
		nextMap := make(map[string]*observe.Counter, curLen+8)
		if cur != nil {
			for k, v := range *cur {
				nextMap[k] = v
			}
		}
		nextMap[normName] = c
		app.eventByNameCounters.Store(&nextMap)
	}
	app.eventByNameCountersMu.Unlock()
	c.Inc()
}

func (app *App) wireEventDrivenTelemetry() {
	app.eventsPublishedCounter = app.Metrics.Counter("rawgo_events_published_total")
	normOpCompleted := "operation.completed"
	if app.eventMetricLimiter != nil {
		normOpCompleted, _ = app.eventMetricLimiter.Record("operation.completed")
	}
	app.opCompletedEventCounter = app.Metrics.Counter(fmt.Sprintf("rawgo_events_by_name_total{event=%q}", normOpCompleted))
	app.Events.Use(func(next event.HandlerFunc) event.HandlerFunc {
		return func(ctx context.Context, ev event.Event) error {
			if tc, ok := observe.TraceContextFromContext(ctx); ok {
				if ev.TraceID == "" {
					ev.TraceID = tc.TraceID
				}
				if ev.SpanID == "" {
					ev.SpanID = tc.SpanID
				}
			}
			normName := ev.Name
			if app.eventMetricLimiter != nil {
				normName, _ = app.eventMetricLimiter.Record(ev.Name)
			}
			app.eventsPublishedCounter.Inc()
			app.incrementEventByNameCounter(normName)

			err := next(ctx, ev)

			if app.shouldBroadcastEvent(ev) {
				redactedEv := event.RedactEvent(ev)
				topic := strings.TrimSpace(redactedEv.BroadcastTopic)
				if topic == "" {
					topic = "events"
				}
				_, _ = app.PublishLiveEnvelope(ctx, topic, redactedEv.Name, "", redactedEv.Payload)
				if app.Live != nil {
					app.Live.BroadcastEvent(redactedEv.Name, redactedEv.Payload)
				}
				if app.LiveEngine != nil {
					app.LiveEngine.BroadcastRoom(ctx, NormalizeRealtimeRoomTopic(topic), redactedEv.Name, redactedEv.Payload)
				}
				app.broadcastUniversalEventEnvelope(ctx, topic, redactedEv)
			}
			return err
		}
	})

	publishPrimitiveTelemetry := func(source string, metricCounter string) func(ctx context.Context, eventName string, meta map[string]any) {
		counter := app.Metrics.Counter(metricCounter)
		isStore := source == "store"
		return func(ctx context.Context, eventName string, meta map[string]any) {
			if ctx == nil {
				ctx = context.Background()
			}
			if isStore {
				app.recordStoreTelemetrySpan(ctx, eventName, meta)
			}
			counter.Inc()
			if !app.hasBroadcastPatterns.Load() && !app.Events.HasPublishObserver(eventName, 1) {
				if rErr := app.Events.RecordUnmatchedFast(ctx); rErr == nil {
					if app.eventsPublishedCounter != nil {
						app.eventsPublishedCounter.Inc()
					}
					normName := eventName
					if app.eventMetricLimiter != nil {
						normName, _ = app.eventMetricLimiter.Record(eventName)
					}
					app.incrementEventByNameCounter(normName)
				}
				return
			}
			ev := app.EnrichEventEnvelopeFromContext(ctx, event.Event{
				Name:     eventName,
				Source:   source,
				Payload:  event.RedactPayload(meta),
				Metadata: meta,
			}, event.KindOperational, event.GuaranteeBestEffort)
			_ = app.Events.Publish(ctx, ev)
		}
	}

	app.DB.SetObserver(publishPrimitiveTelemetry("store", "rawgo_store_events_total"))
	app.Cache.SetObserver(publishPrimitiveTelemetry("cache", "rawgo_cache_events_total"))
	if app.Redis != nil {
		app.Redis.SetObserver(publishPrimitiveTelemetry("redis", "rawgo_redis_events_total"))
	}
	app.Queue.SetObserver(publishPrimitiveTelemetry("queue", "rawgo_queue_events_total"))
	app.Views.SetObserver(publishPrimitiveTelemetry("view", "rawgo_view_renders_total"))
	if app.Live != nil {
		app.Live.SetObserver(publishPrimitiveTelemetry("realtime", "rawgo_live_events_total"))
	}
	if app.LiveEngine != nil {
		emitLive := publishPrimitiveTelemetry("live", "rawgo_live_engine_events_total")
		app.LiveEngine.SetHooks(live.InstrumentationHooks{
			OnMount: func(compName, compID string, p live.Principal, dur time.Duration) {
				emitLive(context.Background(), "live.mounted", map[string]any{
					"component": compName, "id": compID, "user_id": p.UserID, "duration_ms": float64(dur.Microseconds()) / 1000.0,
				})
			},
			OnAction: func(compName, compID, action string, p live.Principal, dur time.Duration, err error) {
				meta := map[string]any{
					"component": compName, "id": compID, "action": action, "user_id": p.UserID, "duration_ms": float64(dur.Microseconds()) / 1000.0,
				}
				if err != nil {
					meta["error"] = err.Error()
				}
				emitLive(context.Background(), "live.action", meta)
			},
		})
	}
	if app.SDSPA != nil {
		emitSDSPA := publishPrimitiveTelemetry("sdspa", "rawgo_sdspa_events_total")
		app.SDSPA.SetHooks(sdspa.InstrumentationHooks{
			OnRequest: func(ev sdspa.NavigationEvent) {
				if !ev.IsSPA {
					return
				}
				emitSDSPA(context.Background(), "sdspa.navigation", map[string]any{
					"method":          ev.Method,
					"path":            ev.Path,
					"status":          ev.Status,
					"is_prefetch":     ev.IsPrefetch,
					"partial_reduced": ev.PartialReduced,
					"full_bytes":      ev.FullBytes,
					"wire_bytes":      ev.WireBytes,
					"duration_ms":     float64(ev.Duration.Microseconds()) / 1000.0,
				})
			},
		})
	}
}

// Start initializes migrations (if registered) and starts background queue workers,
// event workers, and the periodic scheduler. If any startup step fails, all opened
// resources and partially started workers are cleaned up before returning the error.
func (app *App) Start(ctx context.Context) error {
	app.lifecycleMu.Lock()
	defer app.lifecycleMu.Unlock()
	if app.stopped {
		return errors.New("mvc: cannot restart a stopped App instance")
	}
	if app.started {
		return nil
	}
	cleanupOnErr := func(startErr error) error {
		_ = app.shutdownLocked(ctx)
		return startErr
	}
	if app.Migrator != nil {
		if _, err := app.Migrator.Up(ctx); err != nil {
			return cleanupOnErr(err)
		}
	}
	if app.mongoActive && app.MongoClient != nil {
		if err := app.MongoClient.Connect(ctx); err != nil {
			return cleanupOnErr(err)
		}
		if app.MongoMigrator != nil && app.mongoMigrationsCount > 0 {
			if _, err := app.MongoMigrator.Up(ctx); err != nil {
				return cleanupOnErr(err)
			}
		}
	}
	if app.redisPoolActive && app.RedisPool != nil {
		if err := app.RedisPool.Connect(ctx); err != nil {
			return cleanupOnErr(err)
		}
		if app.enableRedisCacheTier && app.Cache != nil {
			app.Cache.WithDistributedBackend(NewRedisCacheBackend(app.RedisPool))
		}
	}
	bgCtx, cancel := context.WithCancel(context.Background())
	app.bgCancel = cancel
	workers, _ := app.Config.Int("QUEUE_WORKERS", 2)
	if workers > 0 {
		app.Queue.StartWorkers(bgCtx, workers)
	}
	if app.MailQueue != nil {
		_, _ = app.MailQueue.Recover()
		app.MailQueue.Start(bgCtx)
	}
	if app.ServiceBroker != nil {
		app.ServiceBroker.Start(bgCtx)
	}
	if app.Monitor != nil {
		_ = app.Monitor.Start(bgCtx)
	}
	app.Events.StartAsyncWorkers(2, 128)
	app.Scheduler.Start(bgCtx, 50*time.Millisecond)
	if app.Reconcile != nil {
		_, _ = app.Reconcile.Recover(bgCtx)
		if err := app.Reconcile.Start(bgCtx); err != nil {
			return cleanupOnErr(err)
		}
	}
	if app.Proxy != nil {
		if err := app.Proxy.Start(bgCtx); err != nil {
			return cleanupOnErr(err)
		}
	}
	app.started = true
	app.Logger.InfoContext(ctx, "mvc application started", slog.String("app", app.Config.String("APP_NAME", "")))
	return nil
}

// Shutdown cleanly stops background workers, the scheduler, SSE connections, and the
// durable store. It is idempotent and safe to call multiple times.
func (app *App) Shutdown(ctx context.Context) error {
	app.lifecycleMu.Lock()
	defer app.lifecycleMu.Unlock()
	return app.shutdownLocked(ctx)
}

func (app *App) shutdownLocked(ctx context.Context) error {
	if app.stopped {
		return nil
	}
	app.stopped = true
	if app.Health != nil {
		app.Health.SetDraining(true)
	}
	if app.bgCancel != nil {
		app.bgCancel()
	}
	if app.inspectorCancel != nil {
		app.inspectorCancel()
		app.inspectorCancel = nil
	}
	var errs []error
	if err := app.Scheduler.Shutdown(ctx); err != nil {
		errs = append(errs, err)
	}
	if err := app.Queue.Shutdown(ctx); err != nil {
		errs = append(errs, err)
	}
	if app.MailQueue != nil {
		if err := app.MailQueue.Shutdown(ctx); err != nil {
			errs = append(errs, err)
		}
	}
	if app.Mailer != nil {
		if err := app.Mailer.Close(); err != nil {
			errs = append(errs, err)
		}
	}
	if app.ServiceBroker != nil {
		if err := app.ServiceBroker.Shutdown(ctx); err != nil {
			errs = append(errs, err)
		}
	}
	if app.ServiceClient != nil {
		app.ServiceClient.CloseIdleConnections()
	}
	if app.Monitor != nil {
		if err := app.Monitor.Shutdown(ctx); err != nil {
			errs = append(errs, err)
		}
	}
	if app.Notifications != nil {
		if err := app.Notifications.Shutdown(ctx); err != nil {
			errs = append(errs, err)
		}
	}
	if app.Push != nil {
		if err := app.Push.Shutdown(ctx); err != nil {
			errs = append(errs, err)
		}
	}
	if err := app.Events.ShutdownAsyncWorkers(ctx); err != nil {
		errs = append(errs, err)
	}
	if err := app.Realtime.Shutdown(ctx); err != nil {
		errs = append(errs, err)
	}
	if app.Live != nil {
		if err := app.Live.Shutdown(ctx); err != nil {
			errs = append(errs, err)
		}
	}
	if app.LiveEngine != nil {
		if err := app.LiveEngine.Shutdown(ctx); err != nil {
			errs = append(errs, err)
		}
	}
	if app.SDSPA != nil {
		if err := app.SDSPA.Shutdown(ctx); err != nil {
			errs = append(errs, err)
		}
	}
	if app.AdminPanel != nil {
		if err := app.AdminPanel.Shutdown(ctx); err != nil {
			errs = append(errs, err)
		}
	}
	if app.Search != nil {
		if err := app.Search.Close(); err != nil {
			errs = append(errs, err)
		}
	}
	if app.Features != nil {
		if err := app.Features.Close(); err != nil {
			errs = append(errs, err)
		}
	}
	if app.Vectors != nil {
		if err := app.Vectors.Close(); err != nil {
			errs = append(errs, err)
		}
	}
	if app.GraphQL != nil {
		app.GraphQL.Close()
	}
	if app.Cluster != nil {
		app.Cluster.Close()
	}
	if app.Analytics != nil {
		if err := app.Analytics.Close(); err != nil {
			errs = append(errs, err)
		}
	}
	if app.TCPServer != nil {
		if err := app.TCPServer.Shutdown(ctx); err != nil {
			errs = append(errs, err)
		}
	}
	if app.WSServer != nil {
		if err := app.WSServer.Shutdown(ctx); err != nil {
			errs = append(errs, err)
		}
	}
	if app.UDPServer != nil {
		if err := app.UDPServer.Shutdown(ctx); err != nil {
			errs = append(errs, err)
		}
	}
	if app.ModelEventHub != nil {
		app.ModelEventHub.Close()
	}
	if err := app.shutdownHitlessHandoffCoordinators(); err != nil {
		errs = append(errs, err)
	}
	if app.UnifiedServer != nil {
		if err := app.UnifiedServer.Shutdown(ctx); err != nil {
			errs = append(errs, err)
		}
	}
	if err := app.shutdownSubprocessPools(ctx); err != nil {
		errs = append(errs, err)
	}
	if app.HybridOutbox != nil {
		if err := app.HybridOutbox.Close(); err != nil {
			errs = append(errs, err)
		}
	}
	if app.Ledger != nil {
		if err := app.Ledger.Close(); err != nil {
			errs = append(errs, err)
		}
	}
	if app.ProcessManager != nil {
		if err := app.ProcessManager.Shutdown(ctx); err != nil {
			errs = append(errs, err)
		}
	}
	if app.DiscoveryAgent != nil {
		if err := app.DiscoveryAgent.Shutdown(ctx); err != nil {
			errs = append(errs, err)
		}
	}
	if app.Discovery != nil {
		if err := app.Discovery.Shutdown(ctx); err != nil {
			errs = append(errs, err)
		}
	}
	if app.Journal != nil {
		if err := app.Journal.Shutdown(ctx); err != nil {
			errs = append(errs, err)
		}
	}
	if app.Reconcile != nil {
		if _, err := app.Reconcile.Shutdown(ctx); err != nil {
			errs = append(errs, err)
		}
	}
	if app.Concurrency != nil {
		if _, err := app.Concurrency.Shutdown(ctx); err != nil {
			errs = append(errs, err)
		}
	}
	if app.ConcurrencyBudget != nil {
		app.ConcurrencyBudget.Close()
	}
	if app.Resilience != nil {
		if err := app.Resilience.Shutdown(ctx); err != nil {
			errs = append(errs, err)
		}
	}
	if app.StructuredLogger != nil {
		if err := app.StructuredLogger.Close(ctx); err != nil {
			errs = append(errs, err)
		}
	}
	if app.RPCClient != nil {
		if err := app.RPCClient.Close(); err != nil {
			errs = append(errs, err)
		}
	}
	if app.RPCServer != nil {
		if err := app.RPCServer.Shutdown(ctx); err != nil {
			errs = append(errs, err)
		}
	}
	if app.Proxy != nil {
		if err := app.Proxy.Shutdown(ctx); err != nil {
			errs = append(errs, err)
		}
	}
	if app.PWA != nil {
		if err := app.PWA.Shutdown(ctx); err != nil {
			errs = append(errs, err)
		}
	}
	if app.Cache != nil {
		if err := app.Cache.Close(); err != nil {
			errs = append(errs, err)
		}
	}
	if app.cacheFileBackend != nil {
		if err := app.cacheFileBackend.Close(); err != nil {
			errs = append(errs, err)
		}
	}
	if app.RedisPool != nil {
		if err := app.RedisPool.Close(); err != nil {
			errs = append(errs, err)
		}
	}
	if app.Redis != nil {
		if err := app.Redis.Close(); err != nil {
			errs = append(errs, err)
		}
	}
	if app.MongoClient != nil {
		if err := app.MongoClient.Close(ctx); err != nil {
			errs = append(errs, err)
		}
	}
	if app.QUIC != nil {
		if err := app.QUIC.StopHTTP3Server(); err != nil {
			errs = append(errs, err)
		}
	}
	if app.MCP != nil {
		if err := app.MCP.Close(); err != nil {
			errs = append(errs, err)
		}
	}
	if app.SQLite != nil {
		if err := app.SQLite.Close(); err != nil {
			errs = append(errs, err)
		}
	}
	if app.SQL != nil {
		if err := app.SQL.Close(); err != nil {
			errs = append(errs, err)
		}
	}
	if app.LSM != nil {
		if err := app.LSM.Close(); err != nil {
			errs = append(errs, err)
		}
	}
	if app.ServiceMesh != nil {
		if err := app.ServiceMesh.Close(); err != nil {
			errs = append(errs, err)
		}
	}
	if app.CRDT != nil {
		if err := app.CRDT.Close(); err != nil {
			errs = append(errs, err)
		}
	}
	if app.Actors != nil {
		if err := app.Actors.Close(ctx); err != nil {
			errs = append(errs, err)
		}
	}
	if app.Gossip != nil {
		if err := app.Gossip.Close(ctx); err != nil {
			errs = append(errs, err)
		}
	}
	if app.TSDB != nil {
		if err := app.TSDB.Close(); err != nil {
			errs = append(errs, err)
		}
	}
	if app.Streams != nil {
		if err := app.Streams.Close(); err != nil {
			errs = append(errs, err)
		}
	}
	if app.Raft != nil {
		if err := app.Raft.Close(); err != nil {
			errs = append(errs, err)
		}
	}
	if err := app.DB.Close(); err != nil {
		errs = append(errs, err)
	}
	if app.KeyHierarchy != nil {
		app.KeyHierarchy.Zero()
	}
	if app.Config != nil {
		if err := app.Config.Close(); err != nil {
			errs = append(errs, err)
		}
	}
	app.Logger.InfoContext(ctx, "mvc application shut down")
	return errors.Join(errs...)
}

// ServeHTTP delegates HTTP handling to the configured Router.
func (app *App) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	app.Router.ServeHTTP(w, r)
}

// NewPageData constructs a view.PageData populated with the request's CSRF token,
// authenticated Principal, and any queued session flash messages.
func (app *App) NewPageData(r *http.Request, title string, data any) view.PageData {
	var flashes []session.FlashMessage
	if sess := session.FromContext(r.Context()); sess != nil {
		flashes = sess.PopFlashes()
	}
	p, _ := security.PrincipalFromContext(r.Context())
	return view.PageData{
		Title:       title,
		CSRFToken:   security.CSRFTokenFromContext(r.Context()),
		CurrentPath: r.URL.Path,
		User:        p,
		Flashes:     flashes,
		Data:        data,
	}
}

// RenderView renders a page template with PageData populated from the current request.
func (app *App) RenderView(w http.ResponseWriter, r *http.Request, status int, page string, title string, data any, errs validation.Errors, old map[string]string) {
	pd := app.NewPageData(r, title, data)
	pd.Errors = errs
	pd.Old = old
	if err := app.Views.Render(w, r, status, page, pd); err != nil {
		app.Logger.ErrorContext(r.Context(), "view render failed", slog.String("page", page), slog.String("error", err.Error()))
		http.Error(w, "Internal Server Error", http.StatusInternalServerError)
	}
}

// RedirectWithFlash adds a one-time flash message to the session and sends a 303 See Other redirect.
func (app *App) RedirectWithFlash(w http.ResponseWriter, r *http.Request, location, kind, message string) {
	if sess := session.FromContext(r.Context()); sess != nil && message != "" {
		sess.AddFlash(kind, message)
	}
	http.Redirect(w, r, location, http.StatusSeeOther)
}

// ListenAndServeGraceful runs an HTTP server powered by rawgo-http (rawhttp.Server)
// on addr (or Config["HTTP_ADDR"] if addr is empty) and drains active requests cleanly
// when ctx is cancelled.
func (app *App) ListenAndServeGraceful(ctx context.Context, addr string) error {
	if strings.TrimSpace(addr) == "" {
		addr = app.Config.String("HTTP_ADDR", "127.0.0.1:8080")
	}
	srv, err := app.NewHTTPServer(rawhttp.WithAddr(addr))
	if err != nil {
		return err
	}
	return srv.ListenAndServe(ctx)
}

// EnqueueJobDAG validates and enqueues a multi-stage topological job DAG on app.Queue via queue.Queue.EnqueueDAG.
func (app *App) EnqueueJobDAG(ctx context.Context, specs []queue.DAGNodeSpec) ([]queue.Job, error) {
	if app == nil || app.Queue == nil {
		return nil, errors.New("mvc: queue is not initialized")
	}
	return app.Queue.EnqueueDAG(ctx, specs)
}

// SetQueueRateLimit configures per-queue token-bucket outbound dispatch pacing on app.Queue.
func (app *App) SetQueueRateLimit(queueName string, ratePerSec float64, burst int) {
	if app == nil || app.Queue == nil {
		return
	}
	app.Queue.SetQueueRateLimit(queueName, ratePerSec, burst)
}

// RememberCacheXFetch executes Vattani-Chierichetti-Lowenstein XFetch probabilistic early
// expiration + single-flight stampede prevention on app.Cache.
func (app *App) RememberCacheXFetch(
	ctx context.Context,
	key string,
	ttl time.Duration,
	beta float64,
	loader func(context.Context) (any, error),
	tags ...string,
) (any, error) {
	if app == nil || app.Cache == nil {
		return loader(ctx)
	}
	return app.Cache.RememberXFetch(ctx, key, ttl, beta, loader, tags...)
}

// NewCacheCuckooFilter creates and optionally attaches a deletable 4-slot bucket cache.CuckooFilter
// to app.Cache for O(1) negative-lookup / cache-penetration shielding.
func (app *App) NewCacheCuckooFilter(capacity uint64, attachToAppCache bool) *cache.CuckooFilter {
	cf := cache.NewCuckooFilter(capacity)
	if attachToAppCache && app != nil && app.Cache != nil {
		app.Cache.AttachCuckooFilter(cf)
	}
	return cf
}

package faker

import (
	"slices"
	"strings"
)

// Built-in locale codes.
const (
	LocaleEnUS = "en_US"
	LocaleEnGB = "en_GB"
	LocaleFrFR = "fr_FR"
	LocaleDeDE = "de_DE"
	LocaleEsES = "es_ES"
	LocaleJaJP = "ja_JP"
)

// CityLocation pairs a city with its corresponding state/region/prefecture and postal prefix
// so generated addresses are internally consistent.
type CityLocation struct {
	City         string `json:"city"`
	Region       string `json:"region"`
	RegionCode   string `json:"region_code"`
	PostalFormat string `json:"postal_format"`
}

// LocaleCatalog holds all RawGo-owned localization dictionaries and formatting rules for a locale.
// Any slice left empty in a custom or secondary locale automatically falls back to FallbackLocale ("en_US").
type LocaleCatalog struct {
	Code                 string         `json:"code"`
	LanguageBCP47        string         `json:"language_bcp47"`
	CountryName          string         `json:"country_name"`
	CountryAlpha2        string         `json:"country_alpha2"`
	CountryAlpha3        string         `json:"country_alpha3"`
	CurrencyCode         string         `json:"currency_code"`
	CurrencySymbol       string         `json:"currency_symbol"`
	DialingPrefix        string         `json:"dialing_prefix"`
	NationalPhonePattern string         `json:"national_phone_pattern"`
	E164PhonePattern     string         `json:"e164_phone_pattern"`
	PostalPatterns       []string       `json:"postal_patterns"`
	MinLat               float64        `json:"min_lat"`
	MaxLat               float64        `json:"max_lat"`
	MinLon               float64        `json:"min_lon"`
	MaxLon               float64        `json:"max_lon"`
	FirstNames           []string       `json:"first_names"`
	LastNames            []string       `json:"last_names"`
	Prefixes             []string       `json:"prefixes"`
	Suffixes             []string       `json:"suffixes"`
	JobTitles            []string       `json:"job_titles"`
	Departments          []string       `json:"departments"`
	Locations            []CityLocation `json:"locations"`
	StreetNames          []string       `json:"street_names"`
	StreetSuffixes       []string       `json:"street_suffixes"`
	CompanyNames         []string       `json:"company_names"`
	CompanySuffixes      []string       `json:"company_suffixes"`
	Industries           []string       `json:"industries"`
	CatchPhrases         []string       `json:"catch_phrases"`
	ProductAdjectives    []string       `json:"product_adjectives"`
	ProductNouns         []string       `json:"product_nouns"`
	ProductCategories    []string       `json:"product_categories"`
	Words                []string       `json:"words"`
}

// Clone returns a deep copy of LocaleCatalog.
func (c LocaleCatalog) Clone() *LocaleCatalog {
	cp := c
	cp.PostalPatterns = slices.Clone(c.PostalPatterns)
	cp.FirstNames = slices.Clone(c.FirstNames)
	cp.LastNames = slices.Clone(c.LastNames)
	cp.Prefixes = slices.Clone(c.Prefixes)
	cp.Suffixes = slices.Clone(c.Suffixes)
	cp.JobTitles = slices.Clone(c.JobTitles)
	cp.Departments = slices.Clone(c.Departments)
	cp.Locations = slices.Clone(c.Locations)
	cp.StreetNames = slices.Clone(c.StreetNames)
	cp.StreetSuffixes = slices.Clone(c.StreetSuffixes)
	cp.CompanyNames = slices.Clone(c.CompanyNames)
	cp.CompanySuffixes = slices.Clone(c.CompanySuffixes)
	cp.Industries = slices.Clone(c.Industries)
	cp.CatchPhrases = slices.Clone(c.CatchPhrases)
	cp.ProductAdjectives = slices.Clone(c.ProductAdjectives)
	cp.ProductNouns = slices.Clone(c.ProductNouns)
	cp.ProductCategories = slices.Clone(c.ProductCategories)
	cp.Words = slices.Clone(c.Words)
	return &cp
}

// SupportedLocales returns the list of built-in locale codes.
func SupportedLocales() []string {
	return []string{
		LocaleEnUS,
		LocaleEnGB,
		LocaleFrFR,
		LocaleDeDE,
		LocaleEsES,
		LocaleJaJP,
	}
}

// RegisterLocale registers or overrides a LocaleCatalog on this Faker instance.
// If the registered locale matches f.Locale(), it becomes active immediately.
func (f *Faker) RegisterLocale(cat LocaleCatalog) error {
	code := normalizeLocaleTag(cat.Code)
	if code == "" {
		return ErrInvalidLocale
	}
	cat.Code = code
	cloned := cat.Clone()

	f.mu.Lock()
	f.customLocales[code] = cloned
	if f.locale == code {
		f.primaryCatalog = cloned
	}
	if f.fallbackLocale == code {
		f.fallbackCatalog = cloned
	}
	f.mu.Unlock()
	return nil
}

func normalizeLocaleTag(raw string) string {
	s := strings.TrimSpace(strings.ReplaceAll(raw, "-", "_"))
	if s == "" {
		return ""
	}
	parts := strings.Split(s, "_")
	if len(parts) == 1 {
		switch strings.ToLower(parts[0]) {
		case "en":
			return LocaleEnUS
		case "fr":
			return LocaleFrFR
		case "de":
			return LocaleDeDE
		case "es":
			return LocaleEsES
		case "ja":
			return LocaleJaJP
		default:
			return strings.ToLower(parts[0])
		}
	}
	return strings.ToLower(parts[0]) + "_" + strings.ToUpper(parts[1])
}

func builtinLocaleOrFallback(code string) *LocaleCatalog {
	if cat, ok := builtinLocales[code]; ok {
		return cat
	}
	return catalogEnUS
}

func (f *Faker) pickCatalogString(getter func(*LocaleCatalog) []string) string {
	f.mu.Lock()
	primary := getter(f.primaryCatalog)
	if len(primary) == 0 {
		primary = getter(f.fallbackCatalog)
	}
	if len(primary) == 0 {
		f.mu.Unlock()
		return ""
	}
	idx := f.prng.Uint64N(uint64(len(primary)))
	val := primary[idx]
	f.mu.Unlock()
	return val
}

func (f *Faker) pickLocation() CityLocation {
	f.mu.Lock()
	locs := f.primaryCatalog.Locations
	if len(locs) == 0 {
		locs = f.fallbackCatalog.Locations
	}
	idx := f.prng.Uint64N(uint64(len(locs)))
	loc := locs[idx]
	f.mu.Unlock()
	return loc
}

func (f *Faker) activeCatalog() *LocaleCatalog {
	f.mu.Lock()
	c := f.primaryCatalog
	f.mu.Unlock()
	return c
}

var (
	commonWords = []string{
		"adaptive", "algorithm", "Allocation", "analytical", "architecture", "asynchronous", "autonomous",
		"backplane", "bandwidth", "baseline", "benchmark", "boundary", "buffer", "cache", "canary",
		"capacity", "catalog", "channel", "checkpoint", "circuit", "cluster", "coalesce", "coherent",
		"collector", "commit", "compiler", "component", "consensus", "container", "context", "controller",
		"convergence", "coordinator", "cryptographic", "cursor", "daemon", "database", "datagram",
		"deadline", "declarative", "deployment", "deterministic", "diagnostic", "digest", "directory",
		"dispatcher", "distributed", "durable", "dynamic", "ecosystem", "elastic", "encryption",
		"endpoint", "engine", "envelope", "ephemeral", "epoch", "event", "execution", "failover",
		"federated", "fiber", "firewall", "firmware", "fixture", "framework", "frontier", "gateway",
		"generator", "governance", "gradient", "graph", "handshake", "hardware", "harmony", "heartbeat",
		"heuristic", "hierarchy", "horizon", "hypervisor", "idempotent", "identity", "immutable",
		"index", "inference", "infrastructure", "ingress", "instance", "integrity", "interface",
		"invariant", "isolation", "iterator", "journal", "kernel", "keyspace", "256-bit", "latency",
		"layer", "ledger", "lifecycle", "limiter", "lineage", "listener", "locality", "manifest",
		"matrix", "mechanism", "memory", "mercury", "mesh", "metadata", "metric", "microservice",
		"middleware", "migration", "mirror", "modular", "monitor", "monotonic", "multiplexer",
		"mutation", "namespace", "network", "nexus", "node", "notification", "observability",
		"orchestrator", "outbox", "packet", "parallel", "parameter", "partition", "payload",
		"persistence", "pipeline", "platform", "policy", "polymorphic", "partitioned", "predicate",
		"primitive", "principal", "priority", "protocol", "provenance", "provider", "proxy", "quorum",
		"quantum", "queue", "radix", "reactive", "registry", "relational", "reliability", "replica",
		"repository", "resilience", "resolution", "resource", "router", "runtime", "sandbox",
		"scheduler", "schema", "security", "segment", "semaphore", "sentinel", "sequence", "serializer",
		"service", "session", "shard", "signature", "simulation", "snapshot", "socket", "spectrum",
		"storage", "stream", "structural", "subsystem", "synthetic", "telemetry", "template", "tenant",
		"terminal", "threshold", "throughput", "timeline", "token", "topology", "trace", "transaction",
		"transport", "traversal", "trigger", "tuple", "upstream", "validation", "vector", "velocity",
		"verification", "version", "virtual", "wavelength", "webhook", "worker", "workflow", "workspace",
	}

	catalogEnUS = &LocaleCatalog{
		Code:                 LocaleEnUS,
		LanguageBCP47:        "en-US",
		CountryName:          "United States",
		CountryAlpha2:        "US",
		CountryAlpha3:        "USA",
		CurrencyCode:         "USD",
		CurrencySymbol:       "$",
		DialingPrefix:        "+1",
		NationalPhonePattern: "(555) 01##-####",
		E164PhonePattern:     "+155501#####",
		PostalPatterns:       []string{"#####", "#####-####"},
		MinLat:               25.84,
		MaxLat:               48.99,
		MinLon:               -124.40,
		MaxLon:               -67.00,
		FirstNames: []string{
			"Alice", "Benjamin", "Clara", "Daniel", "Elena", "felix", "Grace", "Henry",
			"Iris", "Julian", "Katherine", "Liam", "Maya", "Nathan", "Olivia", "Patrick",
			"Quinn", "Rachel", "Samuel", "Tessa", "Victor", "Wendy", "Xavier", "Zoe",
		},
		LastNames: []string{
			"Anderson", "Bennett", "Caldwell", "Donovan", "Ellison", "Fletcher", "Garrison", "Hamilton",
			"Ingram", "Jennings", "Kensington", "Lancaster", "Morrison", "Navarro", "O'Connor", "Prescott",
			"Reynolds", "Sinclair", "Thornton", "Underwood", "Vance", "Whitaker", "York", "Zimmerman",
		},
		Prefixes: []string{"Ms.", "Mr.", "Dr.", "Prof.", "Mx."},
		Suffixes: []string{"Jr.", "Sr.", "III", "PhD", "MD"},
		JobTitles: []string{
			"Principal Systems Architect", "Staff Security Engineer", "Distributed Systems Engineer",
			"Site Reliability Lead", "Product Operations Manager", "Data Platform Engineer",
			"Cloud Infrastructure Architect", "Senior Go Backend Engineer", "Cryptographic Protocol Engineer",
			"Frontend Platform Engineer", "Database Reliability Engineer", "Compliance & Risk Analyst",
		},
		Departments: []string{
			"Platform Engineering", "Security & Cryptography", "Core Infrastructure", "Product Design",
			"Site Reliability", "Data & Analytics", "Enterprise Operations", "Developer Experience",
		},
		Locations: []CityLocation{
			{City: "San Francisco", Region: "California", RegionCode: "CA", PostalFormat: "941##"},
			{City: "Seattle", Region: "Washington", RegionCode: "WA", PostalFormat: "981##"},
			{City: "Austin", Region: "Texas", RegionCode: "TX", PostalFormat: "787##"},
			{City: "Boston", Region: "Massachusetts", RegionCode: "MA", PostalFormat: "021##"},
			{City: "New York", Region: "New York", RegionCode: "NY", PostalFormat: "100##"},
			{City: "Denver", Region: "Colorado", RegionCode: "CO", PostalFormat: "802##"},
			{City: "Chicago", Region: "Illinois", RegionCode: "IL", PostalFormat: "606##"},
			{City: "Atlanta", Region: "Georgia", RegionCode: "GA", PostalFormat: "303##"},
		},
		StreetNames: []string{
			"Market", "Mission", "Commonwealth", "Congress", "Highland", "Cedar", "Maplewood",
			"Redwood", "Sycamore", "beacon", "Hawthorne", "Juniper", "Pacific", "Lexington",
		},
		StreetSuffixes:  []string{"Ave", "St", "Blvd", "Way", "Dr", "Ln", "Ct", "Pkwy"},
		CompanyNames:    []string{"Apex", "Meridian", "Vertex", "Horizon", "Stratos", "Keystone", "Vanguard", "Solstice", "Cobalt", "Aether"},
		CompanySuffixes: []string{"Systems", "Labs", "Technologies", "Cloud", "Dynamics", "Holdings", "Works", "Networks"},
		Industries:      []string{"Cloud Computing", "Cybersecurity", "FinTech", "Industrial Telemetry", "Biotech", "Logistics", "Developer Tools"},
		CatchPhrases: []string{
			"Zero-dependency infrastructure for mission-critical workloads",
			"Deterministic state synchronization across distributed regions",
			"Verifiable cryptographic integrity at wire speed",
			"Self-contained application primitives built for longevity",
		},
		ProductAdjectives: []string{"Modular", "Industrial", "Quantum", "Titanium", "Autonomous", "Low-Latency", "Encrypted", "Precision"},
		ProductNouns:      []string{"Telemetry Node", "Compute Blade", "Hardware Security Module", "Storage Array", "Fiber Transceiver", "Protocol Gateway", "Time Server", "Edge Router"},
		ProductCategories: []string{"Infrastructure", "Security Hardware", "Networking", "Storage", "Observability", "Power Systems"},
		Words:             commonWords,
	}

	catalogEnGB = &LocaleCatalog{
		Code:                 LocaleEnGB,
		LanguageBCP47:        "en-GB",
		CountryName:          "United Kingdom",
		CountryAlpha2:        "GB",
		CountryAlpha3:        "GBR",
		CurrencyCode:         "GBP",
		CurrencySymbol:       "£",
		DialingPrefix:        "+44",
		NationalPhonePattern: "01632 960###",
		E164PhonePattern:     "+441632960###",
		PostalPatterns:       []string{"SW1A #AA", "EC1A #BB", "M1 #AE", "EH1 #NG", "CB2 #TN"},
		MinLat:               50.10,
		MaxLat:               58.60,
		MinLon:               -5.70,
		MaxLon:               1.75,
		FirstNames:           []string{"Arthur", "Beatrice", "Callum", "Eleanor", "Finlay", "Georgia", "Harriet", "Imogen", "Jasper", "Matilda", "Oliver", "Rowan"},
		LastNames:            []string{"Ashworth", "Blackwood", "Cavendish", "Davies", "Fairfax", "Hargreaves", "Kerr", "MacLeod", "Pemberton", "Sterling", "Tudor", "Waverley"},
		Locations: []CityLocation{
			{City: "London", Region: "Greater London", RegionCode: "LND", PostalFormat: "EC1A #BB"},
			{City: "Edinburgh", Region: "Scotland", RegionCode: "SCT", PostalFormat: "EH1 #NG"},
			{City: "Manchester", Region: "Greater Manchester", RegionCode: "MAN", PostalFormat: "M1 #AE"},
			{City: "Cambridge", Region: "Cambridgeshire", RegionCode: "CAM", PostalFormat: "CB2 #TN"},
			{City: "Bristol", Region: "South West", RegionCode: "BST", PostalFormat: "BS1 #AD"},
		},
		StreetNames:     []string{"Fleet", "Regent", "Piccadilly", "Bishopsgate", "Kingsway", "Victoria", "Cromwell", "Threadneedle"},
		StreetSuffixes:  []string{"Road", "Street", "Lane", "Close", "Square", "Gardens", "Terrace"},
		CompanySuffixes: []string{"PLC", "Ltd", "Group", "Partners", "Technologies Ltd"},
	}

	catalogFrFR = &LocaleCatalog{
		Code:                 LocaleFrFR,
		LanguageBCP47:        "fr-FR",
		CountryName:          "France",
		CountryAlpha2:        "FR",
		CountryAlpha3:        "FRA",
		CurrencyCode:         "EUR",
		CurrencySymbol:       "€",
		DialingPrefix:        "+33",
		NationalPhonePattern: "01 99 00 ## ##",
		E164PhonePattern:     "+3319900####",
		PostalPatterns:       []string{"750##", "690##", "330##", "310##"},
		MinLat:               42.33,
		MaxLat:               51.08,
		MinLon:               -4.79,
		MaxLon:               8.23,
		FirstNames:           []string{"Amélie", "Camille", "Chloé", "Étienne", "Gabriel", "Hugo", "Juliette", "Léa", "Lucas", "Manon", "Nicolas", "Théo"},
		LastNames:            []string{"Beaumont", "Chevalier", "Delacroix", "Fontaine", "Garnier", "Laurent", "Lefèvre", "Marchand", "Moreau", "Rousseau", "Tessier", "Valéry"},
		Prefixes:             []string{"Mme", "M.", "Dr", "Pr"},
		Locations: []CityLocation{
			{City: "Paris", Region: "Île-de-France", RegionCode: "IDF", PostalFormat: "750##"},
			{City: "Lyon", Region: "Auvergne-Rhône-Alpes", RegionCode: "ARA", PostalFormat: "690##"},
			{City: "Bordeaux", Region: "Nouvelle-Aquitaine", RegionCode: "NAQ", PostalFormat: "330##"},
			{City: "Toulouse", Region: "Occitanie", RegionCode: "OCC", PostalFormat: "310##"},
		},
		StreetNames:     []string{"de Rivoli", "Saint-Honoré", "Victor Hugo", "de la République", "Montaigne", "Pasteur"},
		StreetSuffixes:  []string{"Rue", "Avenue", "Boulevard", "Place", "Allée"},
		CompanySuffixes: []string{"SAS", "SARL", "SA", "Systèmes", "Numérique"},
	}

	catalogDeDE = &LocaleCatalog{
		Code:                 LocaleDeDE,
		LanguageBCP47:        "de-DE",
		CountryName:          "Germany",
		CountryAlpha2:        "DE",
		CountryAlpha3:        "DEU",
		CurrencyCode:         "EUR",
		CurrencySymbol:       "€",
		DialingPrefix:        "+49",
		NationalPhonePattern: "030 901820###",
		E164PhonePattern:     "+4930901820###",
		PostalPatterns:       []string{"101##", "803##", "200##", "603##"},
		MinLat:               47.27,
		MaxLat:               55.05,
		MinLon:               5.87,
		MaxLon:               15.04,
		FirstNames:           []string{"Alexander", "Clara", "Emilia", "Felix", "Hannah", "Jonas", "Leon", "Lukas", "Marie", "Maximilian", "paul", "Sophie"},
		LastNames:            []string{"Bauer", "Bergmann", "Fischer", "Hoffmann", "Keller", "Krämer", "Lehmann", "Meissner", "Richter", "Schneider", "Vogel", "Wagner"},
		Prefixes:             []string{"Frau", "Herr", "Dr.", "Prof. Dr."},
		Locations: []CityLocation{
			{City: "Berlin", Region: "Berlin", RegionCode: "BE", PostalFormat: "101##"},
			{City: "München", Region: "Bayern", RegionCode: "BY", PostalFormat: "803##"},
			{City: "Hamburg", Region: "Hamburg", RegionCode: "HH", PostalFormat: "200##"},
			{City: "Frankfurt am Main", Region: "Hessen", RegionCode: "HE", PostalFormat: "603##"},
		},
		StreetNames:     []string{"Friedrich", "Goethe", "Schiller", "Kant", "Humboldt", "Linden", "Bahnhof"},
		StreetSuffixes:  []string{"straße", "allee", "platz", "weg", "ufer"},
		CompanySuffixes: []string{"GmbH", "AG", "KG", "Technik GmbH", "Systeme AG"},
	}

	catalogEsES = &LocaleCatalog{
		Code:                 LocaleEsES,
		LanguageBCP47:        "es-ES",
		CountryName:          "Spain",
		CountryAlpha2:        "ES",
		CountryAlpha3:        "ESP",
		CurrencyCode:         "EUR",
		CurrencySymbol:       "€",
		DialingPrefix:        "+34",
		NationalPhonePattern: "910 00 ## ##",
		E164PhonePattern:     "+3491000####",
		PostalPatterns:       []string{"280##", "080##", "410##", "460##"},
		MinLat:               36.00,
		MaxLat:               43.79,
		MinLon:               -9.30,
		MaxLon:               3.33,
		FirstNames:           []string{"Alejandro", "Carmen", "Diego", "Elena", "Javier", "Lucía", "Mateo", "Martina", "Pablo", "Sofía", "Valeria", "Álvaro"},
		LastNames:            []string{"Alonso", "Castillo", "Delgado", "Fernández", "García", "Herrera", "Mendoza", "Morales", "Navarro", "Ortega", "Serrano", "Velázquez"},
		Prefixes:             []string{"Sra.", "Sr.", "Dra.", "Dr."},
		Locations: []CityLocation{
			{City: "Madrid", Region: "Comunidad de Madrid", RegionCode: "MD", PostalFormat: "280##"},
			{City: "Barcelona", Region: "Cataluña", RegionCode: "CT", PostalFormat: "080##"},
			{City: "Sevilla", Region: "Andalucía", RegionCode: "AN", PostalFormat: "410##"},
			{City: "Valencia", Region: "Comunidad Valenciana", RegionCode: "VC", PostalFormat: "460##"},
		},
		StreetNames:     []string{"Mayor", "de Alcalá", "de Serrano", "de la Castellana", "Cervantes", "Velázquez"},
		StreetSuffixes:  []string{"Calle", "Avenida", "Paseo", "Plaza"},
		CompanySuffixes: []string{"S.L.", "S.A.", "Tecnologías S.L.", "Grupo"},
	}

	catalogJaJP = &LocaleCatalog{
		Code:                 LocaleJaJP,
		LanguageBCP47:        "ja-JP",
		CountryName:          "Japan",
		CountryAlpha2:        "JP",
		CountryAlpha3:        "JPN",
		CurrencyCode:         "JPY",
		CurrencySymbol:       "¥",
		DialingPrefix:        "+81",
		NationalPhonePattern: "03-5555-01##",
		E164PhonePattern:     "+813555501##",
		PostalPatterns:       []string{"100-00##", "150-00##", "530-00##", "604-80##"},
		MinLat:               31.00,
		MaxLat:               45.50,
		MinLon:               129.50,
		MaxLon:               145.80,
		FirstNames:           []string{"Haruto", "Yui", "Sota", "Aoi", "Ren", "Hina", "Minato", "Sakura", "Kaito", "Mei", "Riku", "Rin"},
		LastNames:            []string{"Sato", "Suzuki", "Takahashi", "Tanaka", "Watanabe", "Ito", "Yamamoto", "Nakamura", "Kobayashi", "Kato", "Yoshida", "Yamada"},
		Locations: []CityLocation{
			{City: "Chiyoda-ku", Region: "Tokyo", RegionCode: "13", PostalFormat: "100-00##"},
			{City: "Shibuya-ku", Region: "Tokyo", RegionCode: "13", PostalFormat: "150-00##"},
			{City: "Kita-ku", Region: "Osaka", RegionCode: "27", PostalFormat: "530-00##"},
			{City: "Nakagyo-ku", Region: "Kyoto", RegionCode: "26", PostalFormat: "604-80##"},
		},
		StreetNames:     []string{"Marunouchi", "Otemachi", "Roppongi", "Shinjuku", "Umeda", "Karasuma"},
		StreetSuffixes:  []string{"Chome", "Dori", "Block"},
		CompanySuffixes: []string{"K.K.", "Corp.", "Technologies K.K.", "Holdings K.K."},
	}

	builtinLocales = map[string]*LocaleCatalog{
		LocaleEnUS: catalogEnUS,
		LocaleEnGB: catalogEnGB,
		LocaleFrFR: catalogFrFR,
		LocaleDeDE: catalogDeDE,
		LocaleEsES: catalogEsES,
		LocaleJaJP: catalogJaJP,
	}
)

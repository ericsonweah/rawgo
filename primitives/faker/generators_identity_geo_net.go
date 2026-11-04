package faker

import (
	"encoding/hex"
	"fmt"
	"strings"
	"time"
	"unicode"
)

// AddressProfile represents an internally consistent, locale-aware synthetic postal address.
type AddressProfile struct {
	StreetNumber  string  `json:"street_number"`
	StreetName    string  `json:"street_name"`
	StreetAddress string  `json:"street_address"`
	Unit          string  `json:"unit,omitempty"`
	City          string  `json:"city"`
	Region        string  `json:"region"`
	RegionCode    string  `json:"region_code"`
	PostalCode    string  `json:"postal_code"`
	Country       string  `json:"country"`
	CountryCode   string  `json:"country_code"`
	CountryAlpha3 string  `json:"country_alpha3"`
	Latitude      float64 `json:"latitude"`
	Longitude     float64 `json:"longitude"`
}

// PersonProfile represents a coherent synthetic person whose name, username, safe email,
// phone numbers, birth date, age, job title, and locale-matched address agree with one another.
type PersonProfile struct {
	ID            string         `json:"id"`
	FirstName     string         `json:"first_name"`
	LastName      string         `json:"last_name"`
	FullName      string         `json:"full_name"`
	Prefix        string         `json:"prefix,omitempty"`
	Username      string         `json:"username"`
	Email         string         `json:"email"`
	PhoneE164     string         `json:"phone_e164"`
	PhoneNational string         `json:"phone_national"`
	BirthDate     time.Time      `json:"birth_date"`
	Age           int            `json:"age"`
	JobTitle      string         `json:"job_title"`
	Department    string         `json:"department"`
	Locale        string         `json:"locale"`
	Address       AddressProfile `json:"address"`
}

var (
	reservedSafeDomains = []string{
		"example.com",
		"example.org",
		"example.net",
		"corp.example.com",
		"mail.example.org",
		"sandbox.test",
	}
	commonSubdomains = []string{
		"api", "app", "auth", "cdn", "cloud", "console", "data", "edge", "events", "gateway", "metrics", "portal", "status",
	}
	commonMIMETypes = []string{
		"application/json",
		"application/pdf",
		"application/octet-stream",
		"text/plain; charset=utf-8",
		"text/html; charset=utf-8",
		"text/csv",
		"image/png",
		"image/jpeg",
		"image/svg+xml",
		"image/webp",
	}
	commonFileExtensions = []string{
		"json", "csv", "txt", "md", "pdf", "png", "jpg", "svg", "webp", "tar.gz", "log",
	}
	commonUserAgents = []string{
		"Mozilla/5.0 (Macintosh; Intel Mac OS X 15_0) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/156.0.0.0 Safari/537.36",
		"Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/156.0.0.0 Safari/537.36",
		"Mozilla/5.0 (Windows NT 10.0; Win64; x64; rv:135.0) Gecko/20100101 Firefox/135.0",
		"RawGo-TestClient/1.0 (+https://example.org/bot)",
	}
	commonHTTPMethods = []string{"GET", "POST", "PUT", "PATCH", "DELETE", "HEAD", "OPTIONS"}
	commonHTTPStatuses = []int{200, 201, 202, 204, 301, 302, 304, 400, 401, 403, 404, 409, 422, 429, 500, 502, 503}
)

// FirstName returns a locale-appropriate given name.
func (f *Faker) FirstName() string {
	name := f.pickCatalogString(func(c *LocaleCatalog) []string { return c.FirstNames })
	return capitalizeFirst(name)
}

// LastName returns a locale-appropriate family name.
func (f *Faker) LastName() string {
	return f.pickCatalogString(func(c *LocaleCatalog) []string { return c.LastNames })
}

// Prefix returns a locale-appropriate honorific prefix (e.g. "Dr.", "Ms.", "Mme").
func (f *Faker) Prefix() string {
	return f.pickCatalogString(func(c *LocaleCatalog) []string { return c.Prefixes })
}

// Suffix returns a name suffix (e.g. "Jr.", "III", "PhD").
func (f *Faker) Suffix() string {
	return f.pickCatalogString(func(c *LocaleCatalog) []string { return c.Suffixes })
}

// FullName returns a formatted first and last name.
func (f *Faker) FullName() string {
	return f.FirstName() + " " + f.LastName()
}

// JobTitle returns a realistic engineering, operations, or business job title.
func (f *Faker) JobTitle() string {
	return f.pickCatalogString(func(c *LocaleCatalog) []string { return c.JobTitles })
}

// Department returns a company department name.
func (f *Faker) Department() string {
	return f.pickCatalogString(func(c *LocaleCatalog) []string { return c.Departments })
}

// Username generates a normalized lowercase handle derived from a first and last name.
func (f *Faker) Username() string {
	first := asciiSlugToken(f.FirstName())
	last := asciiSlugToken(f.LastName())
	num := f.nextUint64N(900) + 100
	return fmt.Sprintf("%s.%s%d", first, last, num)
}

// Person generates a coherent PersonProfile with an age between 21 and 68 years relative to f.ReferenceTime().
func (f *Faker) Person() PersonProfile {
	p, _ := f.PersonAged(21, 68)
	return p
}

// PersonAged generates a coherent PersonProfile whose BirthDate and Age are bounded within [minAge, maxAge]
// relative to f.ReferenceTime().
func (f *Faker) PersonAged(minAge, maxAge int) (PersonProfile, error) {
	if minAge < 0 || maxAge < minAge || maxAge > 130 {
		return PersonProfile{}, ErrInvalidRange
	}
	bday, age, err := f.BirthDateAndAge(minAge, maxAge)
	if err != nil {
		return PersonProfile{}, err
	}
	first := f.FirstName()
	last := f.LastName()
	slugFirst := asciiSlugToken(first)
	slugLast := asciiSlugToken(last)
	suffixNum := f.nextUint64N(90) + 10
	username := fmt.Sprintf("%s.%s%d", slugFirst, slugLast, suffixNum)
	domain := reservedSafeDomains[f.nextUint64N(uint64(len(reservedSafeDomains)))]
	email := fmt.Sprintf("%s.%s@%s", slugFirst, slugLast, domain)

	return PersonProfile{
		ID:            f.UUIDv4(),
		FirstName:     first,
		LastName:      last,
		FullName:      first + " " + last,
		Prefix:        f.Prefix(),
		Username:      username,
		Email:         email,
		PhoneE164:     f.PhoneE164(),
		PhoneNational: f.PhoneNational(),
		BirthDate:     bday,
		Age:           age,
		JobTitle:      f.JobTitle(),
		Department:    f.Department(),
		Locale:        f.Locale(),
		Address:       f.Address(),
	}, nil
}

// Address generates a locale-consistent AddressProfile where City, Region, PostalCode,
// Country, and Latitude/Longitude bounding boxes match the active locale.
func (f *Faker) Address() AddressProfile {
	cat := f.activeCatalog()
	loc := f.pickLocation()
	streetNum := fmt.Sprintf("%d", f.nextUint64N(8999)+100)
	streetName := f.pickCatalogString(func(c *LocaleCatalog) []string { return c.StreetNames })
	streetSuffix := f.pickCatalogString(func(c *LocaleCatalog) []string { return c.StreetSuffixes })

	var streetLine string
	switch cat.Code {
	case LocaleFrFR, LocaleEsES:
		streetLine = fmt.Sprintf("%s %s %s", streetNum, streetSuffix, streetName)
	case LocaleDeDE:
		streetLine = fmt.Sprintf("%s%s %s", streetName, streetSuffix, streetNum)
	default:
		streetLine = fmt.Sprintf("%s %s %s", streetNum, capitalizeFirst(streetName), streetSuffix)
	}

	unit := ""
	if f.nextUint64N(4) == 0 {
		unit = fmt.Sprintf("Suite %d", f.nextUint64N(800)+100)
	}
	postal := f.Bothify(loc.PostalFormat)
	lat, lon := f.Coordinates()

	return AddressProfile{
		StreetNumber:  streetNum,
		StreetName:    capitalizeFirst(streetName),
		StreetAddress: streetLine,
		Unit:          unit,
		City:          loc.City,
		Region:        loc.Region,
		RegionCode:    loc.RegionCode,
		PostalCode:    postal,
		Country:       cat.CountryName,
		CountryCode:   cat.CountryAlpha2,
		CountryAlpha3: cat.CountryAlpha3,
		Latitude:      lat,
		Longitude:     lon,
	}
}

// Country returns the country name of the active locale.
func (f *Faker) Country() string {
	return f.activeCatalog().CountryName
}

// CountryCode returns the ISO-3166-1 alpha-2 country code of the active locale.
func (f *Faker) CountryCode() string {
	return f.activeCatalog().CountryAlpha2
}

// City returns a city name from the active locale.
func (f *Faker) City() string {
	return f.pickLocation().City
}

// Region returns a state, province, or prefecture name from the active locale.
func (f *Faker) Region() string {
	return f.pickLocation().Region
}

// PostalCode returns a formatted postal code matching the active locale.
func (f *Faker) PostalCode() string {
	loc := f.pickLocation()
	if loc.PostalFormat != "" {
		return f.Bothify(loc.PostalFormat)
	}
	pat := f.pickCatalogString(func(c *LocaleCatalog) []string { return c.PostalPatterns })
	return f.Bothify(pat)
}

// Coordinates returns a (latitude, longitude) pair bounded within the active locale's geographic box.
func (f *Faker) Coordinates() (lat, lon float64) {
	cat := f.activeCatalog()
	minLat, maxLat := cat.MinLat, cat.MaxLat
	minLon, maxLon := cat.MinLon, cat.MaxLon
	if minLat == 0 && maxLat == 0 {
		minLat, maxLat = -60.0, 70.0
		minLon, maxLon = -150.0, 150.0
	}
	lat = roundPrecision(minLat+f.nextFloat64()*(maxLat-minLat), 6)
	lon = roundPrecision(minLon+f.nextFloat64()*(maxLon-minLon), 6)
	return lat, lon
}

// PhoneE164 returns a non-routable synthetic E.164 phone number for the active locale
// (e.g. NANPA +155501XX, UK Ofcom +441632960XXX).
func (f *Faker) PhoneE164() string {
	cat := f.activeCatalog()
	pat := cat.E164PhonePattern
	if pat == "" {
		pat = catalogEnUS.E164PhonePattern
	}
	return f.Numerify(pat)
}

// PhoneNational returns a non-routable synthetic national-format phone number for the active locale.
func (f *Faker) PhoneNational() string {
	cat := f.activeCatalog()
	pat := cat.NationalPhonePattern
	if pat == "" {
		pat = catalogEnUS.NationalPhonePattern
	}
	return f.Numerify(pat)
}

// CurrencyCode returns the ISO-4217 currency code for the active locale (e.g. "USD", "GBP", "EUR", "JPY").
func (f *Faker) CurrencyCode() string {
	cat := f.activeCatalog()
	if cat.CurrencyCode != "" {
		return cat.CurrencyCode
	}
	return "USD"
}

// CurrencySymbol returns the currency symbol for the active locale (e.g. "$", "£", "€", "¥").
func (f *Faker) CurrencySymbol() string {
	cat := f.activeCatalog()
	if cat.CurrencySymbol != "" {
		return cat.CurrencySymbol
	}
	return "$"
}

// LanguageBCP47 returns the BCP-47 language tag for the active locale (e.g. "en-US", "fr-FR").
func (f *Faker) LanguageBCP47() string {
	cat := f.activeCatalog()
	if cat.LanguageBCP47 != "" {
		return cat.LanguageBCP47
	}
	return "en-US"
}

// SafeDomain returns a synthetic domain using RFC 2606 reserved top-level or second-level domains
// (.example.com, .example.org, .example.net, .test) so generated addresses never resolve to live third parties.
func (f *Faker) SafeDomain() string {
	base := reservedSafeDomains[f.nextUint64N(uint64(len(reservedSafeDomains)))]
	if f.nextUint64N(2) == 0 {
		return base
	}
	sub := asciiSlugToken(f.pickCatalogString(func(c *LocaleCatalog) []string { return c.CompanyNames }))
	return sub + "." + base
}

// SafeEmail generates a synthetic email address on an RFC 2606 reserved domain.
func (f *Faker) SafeEmail() string {
	first := asciiSlugToken(f.FirstName())
	last := asciiSlugToken(f.LastName())
	num := f.nextUint64N(900) + 100
	domain := reservedSafeDomains[f.nextUint64N(uint64(len(reservedSafeDomains)))]
	return fmt.Sprintf("%s.%s%d@%s", first, last, num, domain)
}

// EmailWithDomain generates a synthetic email address using the caller-supplied domain.
func (f *Faker) EmailWithDomain(domain string) (string, error) {
	d := strings.TrimSpace(strings.TrimPrefix(domain, "@"))
	if d == "" || strings.ContainsAny(d, " \t\r\n/@") {
		return "", ErrInvalidRange
	}
	first := asciiSlugToken(f.FirstName())
	last := asciiSlugToken(f.LastName())
	return fmt.Sprintf("%s.%s@%s", first, last, strings.ToLower(d)), nil
}

// Subdomain returns a realistic service subdomain label (e.g. "api", "gateway", "telemetry").
func (f *Faker) Subdomain() string {
	return commonSubdomains[f.nextUint64N(uint64(len(commonSubdomains)))]
}

// Hostname returns a synthetic fully-qualified hostname under an RFC 2606 reserved domain.
func (f *Faker) Hostname() string {
	return fmt.Sprintf("%s-%02d.%s", f.Subdomain(), f.nextUint64N(99)+1, f.SafeDomain())
}

// URL returns a synthetic HTTPS URL under an RFC 2606 reserved domain.
func (f *Faker) URL() string {
	return fmt.Sprintf("https://%s/%s/%s", f.Hostname(), f.Word(), f.Slug(2))
}

// Slug generates a URL-safe hyphen-separated slug with wordCount words.
func (f *Faker) Slug(wordCount int) string {
	if wordCount <= 0 {
		wordCount = 3
	}
	if wordCount > 32 {
		wordCount = 32
	}
	parts := make([]string, wordCount)
	for i := 0; i < wordCount; i++ {
		parts[i] = asciiSlugToken(f.Word())
	}
	return strings.Join(parts, "-")
}

// SafeIPv4 returns an IPv4 address strictly from RFC 5737 TEST-NET documentation blocks
// (192.0.2.0/24, 198.51.100.0/24, or 203.0.113.0/24) guaranteed never to route on the public internet.
func (f *Faker) SafeIPv4() string {
	block := f.nextUint64N(3)
	host := f.nextUint64N(254) + 1
	switch block {
	case 0:
		return fmt.Sprintf("192.0.2.%d", host)
	case 1:
		return fmt.Sprintf("198.51.100.%d", host)
	default:
		return fmt.Sprintf("203.0.113.%d", host)
	}
}

// PrivateIPv4 returns an RFC 1918 private network IPv4 address (10.x.x.x, 172.16-31.x.x, or 192.168.x.x).
func (f *Faker) PrivateIPv4() string {
	v := f.nextUint64()
	switch v % 3 {
	case 0:
		return fmt.Sprintf("10.%d.%d.%d", (v>>8)&0xff, (v>>16)&0xff, ((v>>24)%254)+1)
	case 1:
		return fmt.Sprintf("172.%d.%d.%d", 16+((v>>8)%16), (v>>16)&0xff, ((v>>24)%254)+1)
	default:
		return fmt.Sprintf("192.168.%d.%d", (v>>8)&0xff, ((v>>16)%254)+1)
	}
}

// IPv6 returns an RFC 3849 documentation IPv6 address (2001:db8:...).
func (f *Faker) IPv6() string {
	v1 := f.nextUint64()
	v2 := f.nextUint64()
	return fmt.Sprintf("2001:db8:%04x:%04x:%04x:%04x:%04x:%04x",
		uint16(v1), uint16(v1>>16), uint16(v1>>32), uint16(v1>>48),
		uint16(v2), uint16(v2>>16))
}

// MACAddress returns an IEEE 802 locally-administered unicast MAC address (bit 1 of octet 0 set, bit 0 cleared).
func (f *Faker) MACAddress() string {
	v := f.nextUint64()
	b0 := (byte(v) & 0xfc) | 0x02 // locally administered unicast
	return fmt.Sprintf("%02x:%02x:%02x:%02x:%02x:%02x",
		b0, byte(v>>8), byte(v>>16), byte(v>>24), byte(v>>32), byte(v>>40))
}

// UserAgent returns a realistic HTTP User-Agent header string.
func (f *Faker) UserAgent() string {
	return commonUserAgents[f.nextUint64N(uint64(len(commonUserAgents)))]
}

// HTTPMethod returns a standard HTTP method verb.
func (f *Faker) HTTPMethod() string {
	return commonHTTPMethods[f.nextUint64N(uint64(len(commonHTTPMethods)))]
}

// HTTPStatusCode returns a standard HTTP status code.
func (f *Faker) HTTPStatusCode() int {
	return commonHTTPStatuses[f.nextUint64N(uint64(len(commonHTTPStatuses)))]
}

// MIMEType returns a standard IANA media type.
func (f *Faker) MIMEType() string {
	return commonMIMETypes[f.nextUint64N(uint64(len(commonMIMETypes)))]
}

// FileExtension returns a common file extension without a leading dot.
func (f *Faker) FileExtension() string {
	return commonFileExtensions[f.nextUint64N(uint64(len(commonFileExtensions)))]
}

// FileName returns a safe synthetic file name (e.g. "telemetry-snapshot-42.json").
func (f *Faker) FileName() string {
	return fmt.Sprintf("%s-%s-%d.%s",
		asciiSlugToken(f.Word()),
		asciiSlugToken(f.Word()),
		f.nextUint64N(900)+100,
		f.FileExtension())
}

// FilePath returns a synthetic POSIX relative path under "/var/data/".
func (f *Faker) FilePath() string {
	return fmt.Sprintf("/var/data/%s/%s", asciiSlugToken(f.Word()), f.FileName())
}

// SemVer returns a semantic version string (e.g. "v2.4.11").
func (f *Faker) SemVer() string {
	v := f.nextUint64()
	return fmt.Sprintf("v%d.%d.%d", (v%5)+1, (v>>8)%20, (v>>16)%30)
}

// GitCommitSHA returns a 40-character lowercase hexadecimal Git commit digest.
func (f *Faker) GitCommitSHA() string {
	var raw [20]byte
	f.mu.Lock()
	f.prng.Read(raw[:])
	f.mu.Unlock()
	return hex.EncodeToString(raw[:])
}

func capitalizeFirst(s string) string {
	if s == "" {
		return ""
	}
	runes := []rune(s)
	runes[0] = unicode.ToUpper(runes[0])
	return string(runes)
}

func asciiSlugToken(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range strings.ToLower(s) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
		case r == 'é' || r == 'è' || r == 'ê' || r == 'ë':
			b.WriteByte('e')
		case r == 'á' || r == 'à' || r == 'ä' || r == 'â':
			b.WriteByte('a')
		case r == 'í' || r == 'ï' || r == 'î':
			b.WriteByte('i')
		case r == 'ó' || r == 'ö' || r == 'ô':
			b.WriteByte('o')
		case r == 'ú' || r == 'ü' || r == 'û':
			b.WriteByte('u')
		case r == 'ñ':
			b.WriteByte('n')
		case r == 'ç':
			b.WriteByte('c')
		}
	}
	if b.Len() == 0 {
		return "user"
	}
	return b.String()
}

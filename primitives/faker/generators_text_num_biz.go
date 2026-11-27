package faker

import (
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"
)

const crockfordAlphabet = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"

// WeightedChoice pairs a candidate value with a positive selection weight.
type WeightedChoice[T any] struct {
	Value  T
	Weight float64
}

// ArticleDocument represents a structured synthetic article with title, summary, and paragraphs.
type ArticleDocument struct {
	Title      string   `json:"title"`
	Slug       string   `json:"slug"`
	Summary    string   `json:"summary"`
	Paragraphs []string `json:"paragraphs"`
	Body       string   `json:"body"`
}

// CompanyProfile represents a coherent B2B company record with non-live tax and domain identifiers.
type CompanyProfile struct {
	ID          string         `json:"id"`
	Name        string         `json:"name"`
	LegalName   string         `json:"legal_name"`
	Domain      string         `json:"domain"`
	Industry    string         `json:"industry"`
	CatchPhrase string         `json:"catch_phrase"`
	TestTaxID   string         `json:"test_tax_id"`
	Address     AddressProfile `json:"address"`
}

// ProductRecord represents a synthetic catalog product with integer cent pricing.
type ProductRecord struct {
	ID         string `json:"id"`
	SKU        string `json:"sku"`
	Name       string `json:"name"`
	Category   string `json:"category"`
	PriceCents int64  `json:"price_cents"`
	Currency   string `json:"currency"`
	InStock    bool   `json:"in_stock"`
}

// OrderLineItem represents a single line item inside an OrderRecord.
type OrderLineItem struct {
	ProductID      string `json:"product_id"`
	SKU            string `json:"sku"`
	ProductName    string `json:"product_name"`
	Quantity       int    `json:"quantity"`
	UnitPriceCents int64  `json:"unit_price_cents"`
	LineTotalCents int64  `json:"line_total_cents"`
}

// OrderRecord represents an internally consistent order whose line items sum to SubtotalCents,
// and SubtotalCents + TaxCents == TotalCents.
type OrderRecord struct {
	ID            string          `json:"id"`
	OrderNumber   string          `json:"order_number"`
	CustomerID    string          `json:"customer_id"`
	Currency      string          `json:"currency"`
	Status        string          `json:"status"`
	Items         []OrderLineItem `json:"items"`
	SubtotalCents int64           `json:"subtotal_cents"`
	TaxCents      int64           `json:"tax_cents"`
	TotalCents    int64           `json:"total_cents"`
	CreatedAt     time.Time       `json:"created_at"`
}

// InvoiceRecord represents a billing invoice derived from an OrderRecord.
type InvoiceRecord struct {
	ID            string    `json:"id"`
	InvoiceNumber string    `json:"invoice_number"`
	OrderID       string    `json:"order_id"`
	CustomerID    string    `json:"customer_id"`
	Currency      string    `json:"currency"`
	AmountDueCents int64    `json:"amount_due_cents"`
	IssuedAt      time.Time `json:"issued_at"`
	DueAt         time.Time `json:"due_at"`
	Status        string    `json:"status"`
}

// TestCreditCardRecord represents a Luhn-valid synthetic test payment card strictly restricted
// to non-live sandbox prefixes.
type TestCreditCardRecord struct {
	Brand                 string `json:"brand"`
	Number                string `json:"number"`
	Masked                string `json:"masked"`
	CVC                   string `json:"cvc"`
	ExpMonth              int    `json:"exp_month"`
	ExpYear               int    `json:"exp_year"`
	IsSyntheticTestNumber bool   `json:"is_synthetic_test_number"`
}

// Bool returns a uniform pseudorandom boolean.
func (f *Faker) Bool() bool {
	return (f.nextUint64() & 1) == 1
}

// BoolWithProbability returns true with probability p in [0.0, 1.0].
func (f *Faker) BoolWithProbability(p float64) (bool, error) {
	if math.IsNaN(p) || p < 0.0 || p > 1.0 {
		return false, ErrInvalidProbability
	}
	if p == 0.0 {
		return false, nil
	}
	if p == 1.0 {
		return true, nil
	}
	return f.nextFloat64() < p, nil
}

// IntRange returns a uniform pseudorandom int in [min, max] (inclusive), handling full int64 span without overflow.
func (f *Faker) IntRange(min, max int) (int, error) {
	v, err := f.Int64Range(int64(min), int64(max))
	return int(v), err
}

// MustIntRange returns a uniform pseudorandom int in [min, max] or panics if min > max.
func (f *Faker) MustIntRange(min, max int) int {
	v, err := f.IntRange(min, max)
	if err != nil {
		panic(err)
	}
	return v
}

// Int64Range returns a uniform pseudorandom int64 in [min, max] (inclusive) without signed overflow.
func (f *Faker) Int64Range(min, max int64) (int64, error) {
	if min > max {
		return 0, ErrInvalidRange
	}
	if min == max {
		return min, nil
	}
	span := uint64(max) - uint64(min)
	if span == math.MaxUint64 {
		return int64(f.nextUint64()), nil
	}
	offset := f.nextUint64N(span + 1)
	return int64(uint64(min) + offset), nil
}

// Uint64Range returns a uniform pseudorandom uint64 in [min, max] (inclusive).
func (f *Faker) Uint64Range(min, max uint64) (uint64, error) {
	if min > max {
		return 0, ErrInvalidRange
	}
	if min == max {
		return min, nil
	}
	span := max - min
	if span == math.MaxUint64 {
		return f.nextUint64(), nil
	}
	return min + f.nextUint64N(span+1), nil
}

// Float64Range returns a pseudorandom float64 in [min, max).
func (f *Faker) Float64Range(min, max float64) (float64, error) {
	if math.IsNaN(min) || math.IsNaN(max) || math.IsInf(min, 0) || math.IsInf(max, 0) || min > max {
		return 0, ErrInvalidRange
	}
	if min == max {
		return min, nil
	}
	return min + f.nextFloat64()*(max-min), nil
}

// Float64Precision returns a pseudorandom float64 in [min, max] rounded to decimals decimal places.
func (f *Faker) Float64Precision(min, max float64, decimals int) (float64, error) {
	if decimals < 0 || decimals > 12 {
		return 0, ErrInvalidRange
	}
	v, err := f.Float64Range(min, max)
	if err != nil {
		return 0, err
	}
	return roundPrecision(v, decimals), nil
}

// NormalFloat64 returns a normally distributed float64 with the specified mean and standard deviation.
func (f *Faker) NormalFloat64(mean, stdDev float64) float64 {
	return mean + f.nextNormalFloat64()*stdDev
}

// Pick selects a uniform random element from items. Returns ErrEmptySlice if items is empty.
func Pick[T any](f *Faker, items []T) (T, error) {
	var zero T
	if len(items) == 0 {
		return zero, ErrEmptySlice
	}
	idx := f.nextUint64N(uint64(len(items)))
	return items[idx], nil
}

// PickWeighted selects an element from choices proportional to each item's Weight.
func PickWeighted[T any](f *Faker, choices []WeightedChoice[T]) (T, error) {
	var zero T
	if len(choices) == 0 {
		return zero, ErrEmptySlice
	}
	total := 0.0
	for _, c := range choices {
		if math.IsNaN(c.Weight) || math.IsInf(c.Weight, 0) || c.Weight < 0 {
			return zero, ErrInvalidWeight
		}
		total += c.Weight
	}
	if total <= 0 {
		return zero, ErrInvalidWeight
	}
	target := f.nextFloat64() * total
	accum := 0.0
	for _, c := range choices {
		if c.Weight == 0 {
			continue
		}
		accum += c.Weight
		if target < accum {
			return c.Value, nil
		}
	}
	return choices[len(choices)-1].Value, nil
}

// Shuffle performs an in-place Fisher-Yates shuffle on items using f's deterministic PRNG.
func Shuffle[T any](f *Faker, items []T) {
	if len(items) <= 1 {
		return
	}
	f.mu.Lock()
	for i := len(items) - 1; i > 0; i-- {
		j := int(f.prng.Uint64N(uint64(i + 1)))
		items[i], items[j] = items[j], items[i]
	}
	f.mu.Unlock()
}

// Sample selects k distinct elements from items without replacement, preserving a deterministic random order.
func Sample[T any](f *Faker, items []T, k int) ([]T, error) {
	if k < 0 || k > len(items) {
		return nil, ErrInvalidRange
	}
	if k == 0 {
		return []T{}, nil
	}
	pool := slices.Clone(items)
	f.mu.Lock()
	for i := 0; i < k; i++ {
		j := i + int(f.prng.Uint64N(uint64(len(pool)-i)))
		pool[i], pool[j] = pool[j], pool[i]
	}
	f.mu.Unlock()
	return pool[:k], nil
}

// TimeBetween returns a uniform pseudorandom UTC time.Time in [start, end].
func (f *Faker) TimeBetween(start, end time.Time) (time.Time, error) {
	s := start.UTC()
	e := end.UTC()
	if s.After(e) {
		return time.Time{}, ErrInvalidRange
	}
	if s.Equal(e) {
		return s, nil
	}
	diffSec := e.Unix() - s.Unix()
	if diffSec > 0 {
		secOffset, err := f.Int64Range(0, diffSec)
		if err != nil {
			return time.Time{}, err
		}
		return s.Add(time.Duration(secOffset) * time.Second).UTC(), nil
	}
	diffNano := e.Sub(s).Nanoseconds()
	nanoOffset, err := f.Int64Range(0, diffNano)
	if err != nil {
		return time.Time{}, err
	}
	return s.Add(time.Duration(nanoOffset)).UTC(), nil
}

// PastTime returns a timestamp in [ReferenceTime - maxAge, ReferenceTime].
func (f *Faker) PastTime(maxAge time.Duration) time.Time {
	if maxAge <= 0 {
		maxAge = 365 * 24 * time.Hour
	}
	ref := f.ReferenceTime()
	t, _ := f.TimeBetween(ref.Add(-maxAge), ref)
	return t
}

// FutureTime returns a timestamp in [ReferenceTime, ReferenceTime + maxOffset].
func (f *Faker) FutureTime(maxOffset time.Duration) time.Time {
	if maxOffset <= 0 {
		maxOffset = 365 * 24 * time.Hour
	}
	ref := f.ReferenceTime()
	t, _ := f.TimeBetween(ref, ref.Add(maxOffset))
	return t
}

// BirthDateAndAge generates a birth date and exact integer age in [minAge, maxAge] relative to f.ReferenceTime(),
// handling leap-day (Feb 29) birthdays accurately.
func (f *Faker) BirthDateAndAge(minAge, maxAge int) (time.Time, int, error) {
	if minAge < 0 || maxAge < minAge || maxAge > 130 {
		return time.Time{}, 0, ErrInvalidRange
	}
	age, err := f.IntRange(minAge, maxAge)
	if err != nil {
		return time.Time{}, 0, err
	}
	ref := f.ReferenceTime()
	latestBirth := ref.AddDate(-age, 0, 0)
	earliestBirth := ref.AddDate(-(age + 1), 0, 1)
	bday, err := f.TimeBetween(earliestBirth, latestBirth)
	if err != nil {
		return latestBirth, age, nil
	}
	bdayDate := time.Date(bday.Year(), bday.Month(), bday.Day(), 0, 0, 0, 0, time.UTC)
	computedAge := calculateExactAge(bdayDate, ref)
	return bdayDate, computedAge, nil
}

func calculateExactAge(birth, ref time.Time) int {
	years := ref.Year() - birth.Year()
	anniversary := birth.AddDate(years, 0, 0)
	if ref.Before(anniversary) {
		years--
	}
	return years
}

// DurationBetween returns a pseudorandom time.Duration in [min, max].
func (f *Faker) DurationBetween(min, max time.Duration) (time.Duration, error) {
	v, err := f.Int64Range(int64(min), int64(max))
	return time.Duration(v), err
}

// UUIDv4 generates an RFC 9562 Version 4 (variant 10) UUID string from the Faker's deterministic PRNG.
func (f *Faker) UUIDv4() string {
	var b [16]byte
	f.mu.Lock()
	f.prng.Read(b[:])
	f.mu.Unlock()
	b[6] = (b[6] & 0x0f) | 0x40 // Version 4
	b[8] = (b[8] & 0x3f) | 0x80 // Variant 10
	return formatUUID(b)
}

// UUIDv7 generates an RFC 9562 Version 7 k-sortable UUID string using the 48-bit Unix millisecond
// timestamp of ts (or f.ReferenceTime() if ts.IsZero()).
func (f *Faker) UUIDv7(ts time.Time) string {
	if ts.IsZero() {
		ts = f.ReferenceTime()
	}
	ms := uint64(ts.UTC().UnixMilli())
	var b [16]byte
	f.mu.Lock()
	f.prng.Read(b[:])
	f.mu.Unlock()
	b[0] = byte(ms >> 40)
	b[1] = byte(ms >> 32)
	b[2] = byte(ms >> 24)
	b[3] = byte(ms >> 16)
	b[4] = byte(ms >> 8)
	b[5] = byte(ms)
	b[6] = (b[6] & 0x0f) | 0x70 // Version 7
	b[8] = (b[8] & 0x3f) | 0x80 // Variant 10
	return formatUUID(b)
}

func formatUUID(b [16]byte) string {
	var buf [36]byte
	hex.Encode(buf[0:8], b[0:4])
	buf[8] = '-'
	hex.Encode(buf[9:13], b[4:6])
	buf[13] = '-'
	hex.Encode(buf[14:18], b[6:8])
	buf[18] = '-'
	hex.Encode(buf[19:23], b[8:10])
	buf[23] = '-'
	hex.Encode(buf[24:36], b[10:16])
	return string(buf[:])
}

// ULID generates a 26-character Crockford Base32 Universally Unique Lexicographically Sortable Identifier
// using the 48-bit Unix millisecond timestamp of ts (or f.ReferenceTime() if ts.IsZero()).
func (f *Faker) ULID(ts time.Time) string {
	if ts.IsZero() {
		ts = f.ReferenceTime()
	}
	ms := uint64(ts.UTC().UnixMilli()) & 0xffffffffffff
	var rnd [10]byte
	f.mu.Lock()
	f.prng.Read(rnd[:])
	f.mu.Unlock()

	var out [26]byte
	// 48-bit timestamp -> 10 Base32 chars
	out[0] = crockfordAlphabet[(ms>>45)&0x1f]
	out[1] = crockfordAlphabet[(ms>>40)&0x1f]
	out[2] = crockfordAlphabet[(ms>>35)&0x1f]
	out[3] = crockfordAlphabet[(ms>>30)&0x1f]
	out[4] = crockfordAlphabet[(ms>>25)&0x1f]
	out[5] = crockfordAlphabet[(ms>>20)&0x1f]
	out[6] = crockfordAlphabet[(ms>>15)&0x1f]
	out[7] = crockfordAlphabet[(ms>>10)&0x1f]
	out[8] = crockfordAlphabet[(ms>>5)&0x1f]
	out[9] = crockfordAlphabet[ms&0x1f]

	// 80-bit randomness -> 16 Base32 chars
	v0 := binary.BigEndian.Uint64(rnd[0:8])
	v1 := uint64(binary.BigEndian.Uint16(rnd[8:10]))
	out[10] = crockfordAlphabet[(v0>>59)&0x1f]
	out[11] = crockfordAlphabet[(v0>>54)&0x1f]
	out[12] = crockfordAlphabet[(v0>>49)&0x1f]
	out[13] = crockfordAlphabet[(v0>>44)&0x1f]
	out[14] = crockfordAlphabet[(v0>>39)&0x1f]
	out[15] = crockfordAlphabet[(v0>>34)&0x1f]
	out[16] = crockfordAlphabet[(v0>>29)&0x1f]
	out[17] = crockfordAlphabet[(v0>>24)&0x1f]
	out[18] = crockfordAlphabet[(v0>>19)&0x1f]
	out[19] = crockfordAlphabet[(v0>>14)&0x1f]
	out[20] = crockfordAlphabet[(v0>>9)&0x1f]
	out[21] = crockfordAlphabet[(v0>>4)&0x1f]
	out[22] = crockfordAlphabet[((v0&0x0f)<<1)|((v1>>15)&0x01)]
	out[23] = crockfordAlphabet[(v1>>10)&0x1f]
	out[24] = crockfordAlphabet[(v1>>5)&0x1f]
	out[25] = crockfordAlphabet[v1&0x1f]
	return string(out[:])
}

// Hex generates a lowercase hexadecimal string of 2*byteLen characters.
func (f *Faker) Hex(byteLen int) string {
	if byteLen <= 0 {
		return ""
	}
	if byteLen > 4096 {
		byteLen = 4096
	}
	buf := make([]byte, byteLen)
	f.mu.Lock()
	f.prng.Read(buf)
	f.mu.Unlock()
	return hex.EncodeToString(buf)
}

// AlphaNumeric generates a random alphanumeric string ([0-9a-zA-Z]) of the requested length.
func (f *Faker) AlphaNumeric(length int) string {
	if length <= 0 {
		return ""
	}
	if length > 8192 {
		length = 8192
	}
	const chars = "0123456789abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ"
	out := make([]byte, length)
	f.mu.Lock()
	for i := 0; i < length; i++ {
		out[i] = chars[f.prng.Uint64N(uint64(len(chars)))]
	}
	f.mu.Unlock()
	return string(out)
}

// Numerify replaces every '#' in pattern with a pseudorandom decimal digit ('0'..'9').
func (f *Faker) Numerify(pattern string) string {
	if !strings.Contains(pattern, "#") {
		return pattern
	}
	out := []byte(pattern)
	f.mu.Lock()
	for i := range out {
		if out[i] == '#' {
			out[i] = byte('0' + f.prng.Uint64N(10))
		}
	}
	f.mu.Unlock()
	return string(out)
}

// Letterify replaces every '?' in pattern with a pseudorandom uppercase ASCII letter ('A'..'Z').
func (f *Faker) Letterify(pattern string) string {
	if !strings.Contains(pattern, "?") {
		return pattern
	}
	out := []byte(pattern)
	f.mu.Lock()
	for i := range out {
		if out[i] == '?' {
			out[i] = byte('A' + f.prng.Uint64N(26))
		}
	}
	f.mu.Unlock()
	return string(out)
}

// Bothify replaces '#' with a digit ('0'..'9'), '?' with an uppercase letter ('A'..'Z'),
// and '*' with an uppercase alphanumeric character ('0'..'9' or 'A'..'Z').
func (f *Faker) Bothify(pattern string) string {
	if !strings.ContainsAny(pattern, "#?*") {
		return pattern
	}
	const alnum = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZ"
	out := []byte(pattern)
	f.mu.Lock()
	for i := range out {
		switch out[i] {
		case '#':
			out[i] = byte('0' + f.prng.Uint64N(10))
		case '?':
			out[i] = byte('A' + f.prng.Uint64N(26))
		case '*':
			out[i] = alnum[f.prng.Uint64N(uint64(len(alnum)))]
		}
	}
	f.mu.Unlock()
	return string(out)
}

// Template expands "{{token}}" placeholders in tmpl using built-in generators or custom providers
// registered via RegisterProvider.
func (f *Faker) Template(tmpl string) string {
	if !strings.Contains(tmpl, "{{") {
		return f.Bothify(tmpl)
	}
	var b strings.Builder
	b.Grow(len(tmpl) + 32)
	rest := tmpl
	for {
		start := strings.Index(rest, "{{")
		if start < 0 {
			b.WriteString(rest)
			break
		}
		b.WriteString(rest[:start])
		rest = rest[start+2:]
		end := strings.Index(rest, "}}")
		if end < 0 {
			b.WriteString("{{")
			b.WriteString(rest)
			break
		}
		token := strings.TrimSpace(rest[:end])
		rest = rest[end+2:]
		b.WriteString(f.resolveTemplateToken(token))
	}
	return b.String()
}

func (f *Faker) resolveTemplateToken(token string) string {
	switch token {
	case "first_name":
		return f.FirstName()
	case "last_name":
		return f.LastName()
	case "full_name":
		return f.FullName()
	case "username":
		return f.Username()
	case "safe_email", "email":
		return f.SafeEmail()
	case "safe_domain", "domain":
		return f.SafeDomain()
	case "city":
		return f.City()
	case "region", "state":
		return f.Region()
	case "country":
		return f.Country()
	case "country_code":
		return f.CountryCode()
	case "postal_code", "zip":
		return f.PostalCode()
	case "phone_e164", "phone":
		return f.PhoneE164()
	case "uuid_v4", "uuid":
		return f.UUIDv4()
	case "ulid":
		return f.ULID(time.Time{})
	case "company":
		return f.CompanyName()
	case "job_title":
		return f.JobTitle()
	case "word":
		return f.Word()
	case "ipv4":
		return f.SafeIPv4()
	case "ipv6":
		return f.IPv6()
	default:
		if v, err := f.GenerateCustom(token); err == nil {
			return fmt.Sprint(v)
		}
		return f.Bothify(token)
	}
}

// Word returns a single lowercase word from the active dictionary.
func (f *Faker) Word() string {
	w := f.pickCatalogString(func(c *LocaleCatalog) []string { return c.Words })
	return strings.ToLower(w)
}

// Words returns a slice of count words.
func (f *Faker) Words(count int) []string {
	if count <= 0 {
		return nil
	}
	if count > f.MaxBatchSize() {
		count = f.MaxBatchSize()
	}
	out := make([]string, count)
	for i := 0; i < count; i++ {
		out[i] = f.Word()
	}
	return out
}

// Sentence generates a capitalized, period-terminated sentence with wordCount words.
func (f *Faker) Sentence(wordCount int) string {
	if wordCount <= 0 {
		wordCount = 8
	}
	if wordCount > 256 {
		wordCount = 256
	}
	words := f.Words(wordCount)
	words[0] = capitalizeFirst(words[0])
	return strings.Join(words, " ") + "."
}

// Sentences generates count sentences.
func (f *Faker) Sentences(count int) []string {
	if count <= 0 {
		return nil
	}
	if count > 1024 {
		count = 1024
	}
	out := make([]string, count)
	for i := 0; i < count; i++ {
		wc := int(f.nextUint64N(7)) + 6
		out[i] = f.Sentence(wc)
	}
	return out
}

// Paragraph generates a paragraph consisting of sentenceCount sentences separated by spaces.
func (f *Faker) Paragraph(sentenceCount int) string {
	if sentenceCount <= 0 {
		sentenceCount = 4
	}
	return strings.Join(f.Sentences(sentenceCount), " ")
}

// Paragraphs generates count paragraphs.
func (f *Faker) Paragraphs(count int) []string {
	if count <= 0 {
		return nil
	}
	if count > 512 {
		count = 512
	}
	out := make([]string, count)
	for i := 0; i < count; i++ {
		sc := int(f.nextUint64N(3)) + 3
		out[i] = f.Paragraph(sc)
	}
	return out
}

// Title generates a Title-Cased heading with wordCount words.
func (f *Faker) Title(wordCount int) string {
	if wordCount <= 0 {
		wordCount = 5
	}
	if wordCount > 32 {
		wordCount = 32
	}
	words := f.Words(wordCount)
	for i := range words {
		words[i] = capitalizeFirst(words[i])
	}
	return strings.Join(words, " ")
}

// Summary generates a prose summary guaranteed not to exceed maxChars bytes.
func (f *Faker) Summary(maxChars int) string {
	if maxChars <= 0 {
		maxChars = 140
	}
	p := f.Paragraph(3)
	if len(p) <= maxChars {
		return p
	}
	if maxChars <= 3 {
		return p[:maxChars]
	}
	cut := strings.LastIndexByte(p[:maxChars-1], ' ')
	if cut <= 0 {
		return p[:maxChars-1] + "."
	}
	return strings.TrimRight(p[:cut], ".,;:") + "."
}

// Article generates a structured ArticleDocument with a title, slug, summary, and paragraphs.
func (f *Faker) Article(paragraphs int) ArticleDocument {
	if paragraphs <= 0 {
		paragraphs = 3
	}
	title := f.Title(5)
	paras := f.Paragraphs(paragraphs)
	return ArticleDocument{
		Title:      title,
		Slug:       f.Slug(5),
		Summary:    f.Summary(160),
		Paragraphs: paras,
		Body:       strings.Join(paras, "\n\n"),
	}
}

// MarkdownDocument generates a structured Markdown document with a heading and sections.
func (f *Faker) MarkdownDocument(sections int) string {
	if sections <= 0 {
		sections = 2
	}
	if sections > 32 {
		sections = 32
	}
	var b strings.Builder
	b.WriteString("# ")
	b.WriteString(f.Title(5))
	b.WriteString("\n\n")
	b.WriteString(f.Summary(160))
	b.WriteString("\n")
	for i := 0; i < sections; i++ {
		b.WriteString("\n## ")
		b.WriteString(f.Title(4))
		b.WriteString("\n\n")
		b.WriteString(f.Paragraph(3))
		b.WriteString("\n")
	}
	return b.String()
}

// CompanyName returns a synthetic company name with a locale-appropriate suffix.
func (f *Faker) CompanyName() string {
	base := f.pickCatalogString(func(c *LocaleCatalog) []string { return c.CompanyNames })
	suffix := f.pickCatalogString(func(c *LocaleCatalog) []string { return c.CompanySuffixes })
	return base + " " + suffix
}

// Industry returns a business industry vertical.
func (f *Faker) Industry() string {
	return f.pickCatalogString(func(c *LocaleCatalog) []string { return c.Industries })
}

// CatchPhrase returns a synthetic product or enterprise catch phrase.
func (f *Faker) CatchPhrase() string {
	return f.pickCatalogString(func(c *LocaleCatalog) []string { return c.CatchPhrases })
}

// B2BCompany generates a coherent CompanyProfile with a non-live TEST-EIN identifier and matching domain.
func (f *Faker) B2BCompany() CompanyProfile {
	base := f.pickCatalogString(func(c *LocaleCatalog) []string { return c.CompanyNames })
	suffix := f.pickCatalogString(func(c *LocaleCatalog) []string { return c.CompanySuffixes })
	domain := asciiSlugToken(base) + ".example.com"
	return CompanyProfile{
		ID:          f.UUIDv4(),
		Name:        base,
		LegalName:   base + " " + suffix,
		Domain:      domain,
		Industry:    f.Industry(),
		CatchPhrase: f.CatchPhrase(),
		TestTaxID:   f.Numerify("TEST-EIN-##-#######"),
		Address:     f.Address(),
	}
}

// Product generates a coherent ProductRecord with integer cent pricing and locale currency.
func (f *Faker) Product() ProductRecord {
	adj := f.pickCatalogString(func(c *LocaleCatalog) []string { return c.ProductAdjectives })
	noun := f.pickCatalogString(func(c *LocaleCatalog) []string { return c.ProductNouns })
	cat := f.pickCatalogString(func(c *LocaleCatalog) []string { return c.ProductCategories })
	priceCents := int64(f.nextUint64N(49000)+1000) // 10.00 .. 500.00
	return ProductRecord{
		ID:         f.UUIDv4(),
		SKU:        f.Bothify("SKU-???-####"),
		Name:       adj + " " + noun,
		Category:   cat,
		PriceCents: priceCents,
		Currency:   f.CurrencyCode(),
		InStock:    f.nextUint64N(10) > 1,
	}
}

// Order generates a coherent OrderRecord for customerID with 1..maxItems line items whose
// quantities and unit prices sum exactly to SubtotalCents, plus 8% TaxCents and TotalCents.
func (f *Faker) Order(customerID string, maxItems int) OrderRecord {
	if strings.TrimSpace(customerID) == "" {
		customerID = f.UUIDv4()
	}
	if maxItems <= 0 {
		maxItems = 3
	}
	if maxItems > 50 {
		maxItems = 50
	}
	itemCount := int(f.nextUint64N(uint64(maxItems))) + 1
	items := make([]OrderLineItem, itemCount)
	var subtotal int64
	for i := 0; i < itemCount; i++ {
		prod := f.Product()
		qty := int(f.nextUint64N(4)) + 1
		lineTotal := int64(qty) * prod.PriceCents
		subtotal += lineTotal
		items[i] = OrderLineItem{
			ProductID:      prod.ID,
			SKU:            prod.SKU,
			ProductName:    prod.Name,
			Quantity:       qty,
			UnitPriceCents: prod.PriceCents,
			LineTotalCents: lineTotal,
		}
	}
	tax := (subtotal * 8) / 100
	statuses := []string{"pending", "paid", "fulfilled", "shipped"}
	return OrderRecord{
		ID:            f.UUIDv4(),
		OrderNumber:   f.Numerify("ORD-2026-######"),
		CustomerID:    customerID,
		Currency:      f.CurrencyCode(),
		Status:        statuses[f.nextUint64N(uint64(len(statuses)))],
		Items:         items,
		SubtotalCents: subtotal,
		TaxCents:      tax,
		TotalCents:    subtotal + tax,
		CreatedAt:     f.PastTime(30 * 24 * time.Hour),
	}
}

// Invoice generates a coherent InvoiceRecord corresponding to order.
func (f *Faker) Invoice(order OrderRecord) InvoiceRecord {
	issued := order.CreatedAt.Add(5 * time.Minute)
	invStatus := "open"
	if order.Status == "paid" || order.Status == "fulfilled" || order.Status == "shipped" {
		invStatus = "paid"
	}
	return InvoiceRecord{
		ID:             f.UUIDv4(),
		InvoiceNumber:  f.Numerify("INV-2026-######"),
		OrderID:        order.ID,
		CustomerID:     order.CustomerID,
		Currency:       order.Currency,
		AmountDueCents: order.TotalCents,
		IssuedAt:       issued,
		DueAt:          issued.Add(30 * 24 * time.Hour),
		Status:         invStatus,
	}
}

// TestCreditCard generates a Luhn-valid synthetic test card using strictly non-live sandbox IIN prefixes
// ("visa" -> 424242..., "mastercard" -> 555555..., "amex" -> 378282...).
func (f *Faker) TestCreditCard(brand string) TestCreditCardRecord {
	norm := strings.ToLower(strings.TrimSpace(brand))
	var prefix string
	length := 16
	cvcLen := 3
	switch norm {
	case "mastercard", "mc":
		norm = "mastercard"
		prefix = "555555"
	case "amex", "american_express":
		norm = "amex"
		prefix = "378282"
		length = 15
		cvcLen = 4
	default:
		norm = "visa"
		prefix = "424242"
	}

	digits := make([]byte, length)
	copy(digits, prefix)
	f.mu.Lock()
	for i := len(prefix); i < length-1; i++ {
		digits[i] = byte('0' + f.prng.Uint64N(10))
	}
	expMonth := int(f.prng.Uint64N(12)) + 1
	expYear := f.refTime.Year() + int(f.prng.Uint64N(4)) + 1
	f.mu.Unlock()

	digits[length-1] = computeLuhnCheckDigit(digits[:length-1])
	numStr := string(digits)
	last4 := numStr[len(numStr)-4:]
	cvcPattern := "###"
	if cvcLen == 4 {
		cvcPattern = "####"
	}

	return TestCreditCardRecord{
		Brand:                 norm,
		Number:                numStr,
		Masked:                "****-****-****-" + last4,
		CVC:                   f.Numerify(cvcPattern),
		ExpMonth:              expMonth,
		ExpYear:               expYear,
		IsSyntheticTestNumber: true,
	}
}

func computeLuhnCheckDigit(payload []byte) byte {
	sum := 0
	doubleDigit := true
	for i := len(payload) - 1; i >= 0; i-- {
		d := int(payload[i] - '0')
		if doubleDigit {
			d *= 2
			if d > 9 {
				d -= 9
			}
		}
		sum += d
		doubleDigit = !doubleDigit
	}
	check := (10 - (sum % 10)) % 10
	return byte('0' + check)
}

// VerifyLuhn reports whether a numeric string satisfies the ISO/IEC 7812 Luhn checksum algorithm.
func VerifyLuhn(number string) bool {
	cleaned := strings.ReplaceAll(strings.ReplaceAll(strings.TrimSpace(number), "-", ""), " ", "")
	if len(cleaned) < 12 || len(cleaned) > 19 {
		return false
	}
	for i := 0; i < len(cleaned); i++ {
		if cleaned[i] < '0' || cleaned[i] > '9' {
			return false
		}
	}
	expected := computeLuhnCheckDigit([]byte(cleaned[:len(cleaned)-1]))
	return cleaned[len(cleaned)-1] == expected
}

// TestIBAN generates an ISO 13616 mod-97 valid synthetic test IBAN using the literal "TEST" bank code.
func (f *Faker) TestIBAN(countryCode string) string {
	cc := strings.ToUpper(strings.TrimSpace(countryCode))
	if len(cc) != 2 || cc[0] < 'A' || cc[0] > 'Z' || cc[1] < 'A' || cc[1] > 'Z' {
		cc = f.CountryCode()
		if len(cc) != 2 {
			cc = "GB"
		}
	}
	bban := "TEST" + f.Numerify("00001234######")
	rearranged := bban + cc + "00"
	mod := ibanMod97(rearranged)
	check := 98 - mod
	return fmt.Sprintf("%s%02d%s", cc, check, bban)
}

// VerifyIBAN reports whether iban satisfies ISO 13616 mod-97 validation.
func VerifyIBAN(iban string) bool {
	cleaned := strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(iban), " ", ""))
	if len(cleaned) < 15 || len(cleaned) > 34 {
		return false
	}
	rearranged := cleaned[4:] + cleaned[:4]
	return ibanMod97(rearranged) == 1
}

func ibanMod97(rearranged string) int {
	rem := 0
	for i := 0; i < len(rearranged); i++ {
		ch := rearranged[i]
		if ch >= '0' && ch <= '9' {
			rem = (rem*10 + int(ch-'0')) % 97
		} else if ch >= 'A' && ch <= 'Z' {
			val := int(ch-'A') + 10
			rem = (rem*100 + val) % 97
		} else {
			return -1
		}
	}
	return rem
}

// TestSSN returns a synthetic US SSN-formatted string using the 900-XX-XXXX ITIN/non-SSA prefix,
// which the Social Security Administration never assigns as a real SSN.
func (f *Faker) TestSSN() string {
	return f.Numerify("900-##-####")
}

func roundPrecision(val float64, decimals int) float64 {
	factor := math.Pow10(decimals)
	return math.Round(val*factor) / factor
}

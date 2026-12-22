package seed

import (
	"fmt"
	"math"
	"math/rand/v2"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/MayR-Labs/dbman-go/internal/db"
)

// item is what one row is about, so that its columns agree with each other
type item struct {
	r                   *rand.Rand
	now                 time.Time
	try, n              int
	loc                 *locale
	place               place
	first, last, handle string
	name                string // what the row itself is called
	created             time.Time
}

func pick[T any](r *rand.Rand, from []T) T { return from[r.IntN(len(from))] }

func (p *planner) newItem(t *table, try int) *item {
	it := &item{r: p.r, now: p.o.Now.UTC().Truncate(time.Second), try: try, n: len(t.rows) + 1, loc: &nigeria}
	if p.o.Locale == "world" || (p.o.Locale == "mixed" && p.r.IntN(2) == 0) {
		it.loc = &world
	}
	it.place = pick(p.r, it.loc.places)
	it.first, it.last = pick(p.r, it.loc.first), pick(p.r, it.loc.last)
	it.handle = ascii(it.first) + "." + ascii(it.last)
	if try > 0 || p.r.IntN(5) == 0 {
		it.handle += strconv.Itoa(2 + p.r.IntN(98*(try+1)))
	}
	it.created = it.now.Add(-time.Duration(p.r.Int64N(int64(365 * 24 * time.Hour)))).Truncate(time.Second)
	switch about(t.Name) {
	case "person":
		it.name = it.first + " " + it.last
	case "product":
		it.name = pick(p.r, products)
	case "category":
		it.name = pick(p.r, categories)
	case "company":
		it.name = pick(p.r, it.loc.companies)
	case "place":
		it.name = it.place.city
	case "bank":
		it.name = pick(p.r, it.loc.banks).name
	case "title":
		it.name = pick(p.r, titles)
	default:
		it.name = capital(pick(p.r, words)) + " " + pick(p.r, words)
	}
	if try > 4 {
		it.name += " " + strconv.Itoa(2+p.r.IntN(20*try))
	}
	return it
}

var subjects = []struct {
	about string
	parts []string
}{
	{"bank", []string{"bank"}},
	{"category", []string{"categor", "tag", "department", "genre", "topic", "collection"}},
	{"person", []string{"user", "customer", "client", "person", "people", "employee", "staff", "student", "teacher", "member", "contact", "author", "patient", "driver", "admin", "guest", "profile", "subscriber", "lead", "candidate", "owner", "player", "agent", "buyer", "seller", "doctor", "beneficiar", "recipient"}},
	{"company", []string{"compan", "vendor", "supplier", "merchant", "shop", "store", "business", "organi", "team", "brand", "tenant", "partner", "school"}},
	{"title", []string{"post", "article", "blog", "page", "course", "lesson", "event", "project", "task", "book", "news", "ticket", "todo", "document", "movie", "song"}},
	{"product", []string{"product", "item", "good", "listing", "menu", "variant", "inventor"}},
	{"place", []string{"cities", "city", "location", "branch", "region", "warehouse", "place"}},
}

func about(table string) string {
	table = strings.ToLower(table)
	for _, s := range subjects {
		for _, part := range s.parts {
			if strings.Contains(table, part) {
				return s.about
			}
		}
	}
	return ""
}

// tokens splits a column's name: "createdAt" and "created_at" are the same
func tokens(name string) []string {
	var out []string
	var b strings.Builder
	end := func() {
		if b.Len() > 0 {
			out = append(out, strings.ToLower(b.String()))
			b.Reset()
		}
	}
	prev := ' '
	for _, r := range name {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) {
			end()
		} else {
			if unicode.IsUpper(r) && unicode.IsLower(prev) {
				end()
			}
			b.WriteRune(r)
		}
		prev = r
	}
	end()
	return out
}

type name struct {
	all  string // with underscores
	toks []string
}

func (n name) has(any ...string) bool {
	for _, a := range any {
		if strings.Contains(a, "_") {
			if strings.Contains("_"+n.all+"_", "_"+a+"_") {
				return true
			}
			continue
		}
		for _, t := range n.toks {
			if t == a {
				return true
			}
		}
	}
	return false
}

func (n name) last() string {
	if len(n.toks) == 0 {
		return ""
	}
	return n.toks[len(n.toks)-1]
}

type makes = func(*item) (string, bool)

func of(f func(*item) string) makes { return func(it *item) (string, bool) { return f(it), false } }

func oneOf(from ...string) makes { return of(func(it *item) string { return pick(it.r, from) }) }

// sometimes leaves a value out in some rows
func sometimes(percent int, m makes) makes {
	return func(it *item) (string, bool) {
		s, null := m(it)
		return s, null || it.r.IntN(100) < percent
	}
}

// maker returns what makes a column's values, and whether its name or type
// says what they are. nil means dbman can't tell.
func (p *planner) maker(t *table, c *db.Column) (makes, bool) {
	toks := tokens(c.Name)
	n := name{strings.Join(toks, "_"), toks}
	if len(c.Enum) > 0 {
		return oneOf(c.Enum...), true
	}
	if from := allowed(t.SQL, c.Name); len(from) > 0 {
		return oneOf(from...), true
	}
	if set := t.kinds[c.Name]; len(set) > 0 {
		from := make([]string, 0, len(set))
		for v := range set {
			from = append(from, v)
		}
		sort.Strings(from)
		return oneOf(from...), true
	}
	switch c.Class {
	case db.ClassBool:
		m, known := boolean(n)
		return m, known
	case db.ClassDate, db.ClassDatetime, db.ClassTime:
		m, _ := when(n, c)
		return m, true
	case db.ClassInt, db.ClassNum:
		return number(n, c)
	case db.ClassJSON:
		return of(func(*item) string { return "{}" }), false
	case db.ClassText, db.ClassAny:
		m, known := textFor(n, c, t)
		return fit(m, c), known
	case db.ClassOther:
		switch strings.ToLower(c.Type) {
		case "inet":
			return of(ip), true
		case "uuid":
			return of(uuid), true
		case "money":
			return of(func(it *item) string { return money(it, 2, 90_000) }), true
		case "citext":
			m, known := textFor(n, c, t)
			return m, known
		}
	}
	return nil, false
}

func boolean(n name) (makes, bool) {
	yes := func(percent int) makes {
		return of(func(it *item) string { return strconv.FormatBool(it.r.IntN(100) < percent) })
	}
	switch {
	case n.has("deleted", "archived", "banned", "blocked", "suspended", "locked", "hidden", "spam", "refunded"):
		return yes(6), true
	case n.has("active", "enabled", "verified", "published", "visible", "available", "confirmed", "approved"):
		return yes(85), true
	}
	return yes(50), false
}

// when makes dates and times, in the form the column holds
func when(n name, c *db.Column) (makes, bool) {
	form := func(t time.Time) string {
		switch c.Class {
		case db.ClassDate:
			return t.Format("2006-01-02")
		case db.ClassTime:
			return t.Format("15:04:05")
		case db.ClassInt, db.ClassNum:
			return strconv.FormatInt(t.Unix(), 10)
		case db.ClassDatetime:
			return t.Format("2006-01-02 15:04:05")
		}
		if n.last() == "date" || n.has("birthday", "dob", "date_of_birth") {
			return t.Format("2006-01-02")
		}
		return t.Format("2006-01-02 15:04:05")
	}
	after := func(it *item, most time.Duration) time.Time {
		room := min(it.now.Sub(it.created), most)
		return it.created.Add(time.Duration(it.r.Int64N(int64(room) + 1))).Truncate(time.Second)
	}
	day := 24 * time.Hour
	switch {
	case n.has("birth", "birthday", "dob", "born"):
		return of(func(it *item) string { return form(it.now.AddDate(-18-it.r.IntN(55), -it.r.IntN(12), -it.r.IntN(28))) }), true
	case n.has("deleted", "archived", "banned", "suspended", "locked", "cancelled", "canceled", "refunded", "failed"):
		return sometimes(92, of(func(it *item) string { return form(after(it, 60*day)) })), true
	case n.has("expires", "expiry", "expired", "expiration", "due", "ends", "end", "deadline", "scheduled", "next", "until"):
		return of(func(it *item) string { return form(it.now.Add(time.Duration(it.r.Int64N(int64(180 * day))))) }), true
	case n.has("created", "inserted", "joined", "registered", "placed", "ordered", "start", "starts", "started", "date", "hired", "issued"):
		return of(func(it *item) string { return form(it.created) }), true
	case n.has("updated", "modified", "changed"):
		return of(func(it *item) string { return form(after(it, 30*day)) }), true
	}
	return sometimes(30, of(func(it *item) string { return form(after(it, 14*day)) })), false
}

func isWhen(n name) bool {
	return (n.last() == "at" || n.last() == "on") && len(n.toks) > 1 || n.last() == "date" || n.last() == "timestamp" || n.has("dob", "birthday")
}

var size = regexp.MustCompile(`\((\d+)(?:\s*,\s*(\d+))?\)`)

// money is a sum that looks like a price: round, or with cents
func money(it *item, decimals, top int) string {
	steps := []int{50, 100, 250, 500, 1000}
	step := steps[it.r.IntN(len(steps))]
	if top <= step {
		step = 1
	}
	n := (1 + it.r.IntN(max(1, top/step))) * step
	if decimals == 0 {
		return strconv.Itoa(n)
	}
	cents := pick(it.r, []int{0, 0, 0, 50, 99, 95, 25})
	if n == top {
		cents = 0
	}
	return fmt.Sprintf("%d.%02d", n, cents)
}

func number(n name, c *db.Column) (makes, bool) {
	up := strings.ToUpper(c.Type)
	most, decimals := math.MaxInt32, 0
	if c.Class == db.ClassNum {
		decimals = 2
		if m := size.FindStringSubmatch(up); m != nil && !strings.HasPrefix(up, "FLOAT") && !strings.HasPrefix(up, "DOUBLE") {
			whole, _ := strconv.Atoi(m[1])
			frac, _ := strconv.Atoi(m[2])
			decimals = min(frac, 2)
			whole -= frac
			if whole < 9 {
				most = int(math.Pow10(max(0, whole))) - 1
			}
		}
	} else {
		switch {
		case strings.HasPrefix(up, "TINYINT"):
			most = 127
		case strings.HasPrefix(up, "SMALLINT"), up == "INT2":
			most = 32767
		case strings.HasPrefix(up, "BIT"):
			most = 1
		}
	}
	between := func(lo, hi int) makes {
		hi = min(hi, most)
		lo = min(lo, hi)
		return of(func(it *item) string {
			v := strconv.Itoa(lo + it.r.IntN(hi-lo+1))
			if decimals > 0 && hi > lo && v != strconv.Itoa(hi) {
				return fmt.Sprintf("%s.%0*d", v, decimals, it.r.IntN(int(math.Pow10(decimals))))
			}
			return v
		})
	}
	whole := func(lo, hi int) makes {
		decimals = 0
		return between(lo, hi)
	}
	switch {
	case n.has("lat", "latitude"):
		return of(func(it *item) string { return fmt.Sprintf("%.5f", 4.5+it.r.Float64()*8.5) }), true
	case n.has("lng", "lon", "long", "longitude"):
		return of(func(it *item) string { return fmt.Sprintf("%.5f", 3+it.r.Float64()*10) }), true
	case isWhen(n) && most > 1<<30:
		m, _ := when(n, c)
		return m, true
	case strings.HasPrefix(up, "YEAR"), n.has("year"):
		return of(func(it *item) string { return strconv.Itoa(it.now.Year() - it.r.IntN(25)) }), true
	case n.has("price", "amount", "total", "subtotal", "cost", "fee", "balance", "salary", "revenue", "budget", "paid", "spent", "refund", "credit", "debit", "wage", "tax", "shipping"):
		top := min(most, 90_000)
		return of(func(it *item) string { return money(it, decimals, top) }), true
	case n.has("percent", "percentage", "discount", "rate", "margin"):
		return between(0, min(most, 30)), true
	case n.has("rating", "stars", "score"):
		return whole(1, 5), true
	case n.has("age"):
		return whole(18, 75), true
	case n.has("quantity", "qty", "units"):
		return whole(1, 5), true
	case n.has("stock", "count", "views", "likes", "visits", "inventory", "available"):
		return whole(0, 200), true
	case n.has("position", "order", "sort", "rank", "sequence", "line"):
		return of(func(it *item) string { return strconv.Itoa(1 + (it.n-1)%max(1, most)) }), true
	case n.has("is", "has", "active", "enabled", "verified", "flag"):
		return whole(0, 1), true
	case n.has("weight", "height", "width", "length", "size", "duration", "minutes", "seconds", "hours", "distance"):
		return between(1, 120), true
	case n.has("phone", "mobile"):
		return of(func(it *item) string { return fmt.Sprintf("800555%04d", it.r.IntN(10_000)) }), true
	}
	return whole(1, 100), false
}

func ip(it *item) string {
	return pick(it.r, []string{"192.0.2.", "198.51.100.", "203.0.113."}) + strconv.Itoa(1+it.r.IntN(254))
}

func uuid(it *item) string {
	a, b := it.r.Uint64(), it.r.Uint64()
	return fmt.Sprintf("%08x-%04x-4%03x-%04x-%012x", uint32(a>>32), uint16(a>>16), uint16(a)&0xfff, 0x8000|uint16(b>>48)&0x3fff, b&0xffffffffffff)
}

func (it *item) phone() string {
	if it.loc == &nigeria {
		return fmt.Sprintf("0800555%04d", it.r.IntN(10_000))
	}
	return fmt.Sprintf("+1%d%02d55501%02d", 2+it.r.IntN(8), it.r.IntN(100), it.r.IntN(100))
}

func (it *item) digits(zeros, n int) string {
	return strings.Repeat("0", zeros) + fmt.Sprintf("%0*d", n, it.r.Int64N(int64(math.Pow10(n))))
}

func (it *item) code(n int) string {
	const from = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"
	b := make([]byte, n)
	for i := range b {
		b[i] = from[it.r.IntN(len(from))]
	}
	return string(b)
}

func (it *item) text(lines int) string {
	out := make([]string, 1+it.r.IntN(lines))
	for i := range out {
		out[i] = pick(it.r, sentences)
	}
	return strings.Join(out, " ")
}

func textFor(n name, c *db.Column, t *table) (makes, bool) {
	kind := about(t.Name)
	person := kind == "person" || kind == ""
	switch {
	case strings.EqualFold(c.Type, "uuid"), n.has("uuid", "guid"):
		return of(uuid), true
	case n.has("email", "mail"):
		return of(func(it *item) string { return it.handle + "@example.com" }), true
	case n.has("phone", "mobile", "tel", "telephone", "whatsapp", "msisdn", "fax"):
		return of((*item).phone), true
	case n.has("first_name", "firstname", "given_name", "forename"):
		return of(func(it *item) string { return it.first }), true
	case n.has("last_name", "lastname", "surname", "family_name"):
		return of(func(it *item) string { return it.last }), true
	case n.has("middle_name", "middlename"):
		return sometimes(50, of(func(it *item) string { return pick(it.r, it.loc.first) })), true
	case n.has("username", "user_name", "login", "handle", "nickname"):
		return of(func(it *item) string { return strings.ReplaceAll(it.handle, ".", "_") }), true
	case n.has("password", "passwd", "secret"):
		return of(func(it *item) string { return "not-a-real-hash-" + strings.ToLower(it.code(12)) }), true
	case n.has("token", "hash", "session", "signature", "nonce"):
		return of(func(it *item) string { return strings.ToLower(it.code(32)) }), true
	case n.has("bank_code", "sort_code"):
		return of(func(it *item) string { return pick(it.r, it.loc.banks).code }), true
	case n.has("account_number", "account_no", "acct_no", "nuban", "iban"):
		return of(func(it *item) string { return it.digits(4, 6) }), true
	case n.has("account_name", "holder"), n.has("card_name"):
		return of(func(it *item) string { return it.first + " " + it.last }), true
	case n.has("bank", "bank_name"):
		return of(func(it *item) string { return pick(it.r, it.loc.banks).name }), true
	case n.has("bvn", "nin", "ssn", "tin", "tax_id", "passport", "national_id"):
		return of(func(it *item) string { return it.digits(3, 8) }), true
	case n.has("ip", "ip_address"):
		return of(ip), true
	case n.has("user_agent", "agent"):
		return oneOf("Mozilla/5.0 (iPhone)", "Mozilla/5.0 (Android)", "Mozilla/5.0 (Windows NT 10.0)", "Mozilla/5.0 (Macintosh)"), true
	case n.has("avatar", "photo", "image", "picture", "logo", "thumbnail", "cover"):
		return of(func(it *item) string { return "https://example.com/images/" + slug(it.name) + ".jpg" }), true
	case n.has("url", "website", "link", "homepage", "href"):
		return of(func(it *item) string { return "https://example.com/" + slug(it.name) }), true
	case n.has("slug", "permalink"):
		return of(func(it *item) string { return slug(it.name) }), true
	case n.has("city", "town"):
		return of(func(it *item) string { return it.place.city }), true
	case n.has("country_code"), n.has("country") && maxLen(c) == 2:
		return of(func(it *item) string { return it.place.code }), true
	case n.has("country", "nationality"):
		return of(func(it *item) string { return it.place.country }), true
	case n.has("province", "region", "county", "lga"), n.has("state") && t.cols["city"] > 0, n.has("state_of_origin"):
		return of(func(it *item) string { return it.place.state }), true
	case n.has("address", "street", "address1", "line1"):
		return of(func(it *item) string {
			return fmt.Sprintf("%d %s, %s", 1+it.r.IntN(180), pick(it.r, it.loc.streets), it.place.city)
		}), true
	case n.has("zip", "postcode", "postal", "zipcode"):
		return of(func(it *item) string { return it.digits(1, 5) }), true
	case n.has("currency"):
		return of(func(it *item) string { return it.place.currency }), true
	case n.has("timezone", "time_zone", "tz"):
		return oneOf("Africa/Lagos", "Europe/London", "America/New_York", "Asia/Tokyo"), true
	case n.has("language", "locale", "lang"):
		return oneOf("en", "fr", "yo", "ig", "ha"), true
	case n.has("gender", "sex"):
		return oneOf("female", "male"), true
	case n.has("status", "state"):
		switch low := strings.ToLower(t.Name); {
		case strings.Contains(low, "order"), strings.Contains(low, "shipment"), strings.Contains(low, "deliver"):
			return oneOf("pending", "paid", "shipped", "delivered", "cancelled"), true
		case strings.Contains(low, "pay"), strings.Contains(low, "transaction"), strings.Contains(low, "transfer"):
			return oneOf("success", "success", "pending", "failed"), true
		case kind == "title":
			return oneOf("draft", "published", "archived"), true
		}
		return oneOf("active", "active", "pending", "inactive"), true
	case n.has("role"):
		return oneOf("member", "member", "editor", "admin"), true
	case n.has("priority", "severity"):
		return oneOf("low", "medium", "high"), true
	case n.has("provider", "gateway"):
		return oneOf("Paystack", "Flutterwave", "Stripe"), true
	case n.has("method", "channel", "payment_type"):
		return oneOf("card", "transfer", "cash", "ussd"), true
	case n.has("colour", "color"):
		return oneOf(colours...), true
	case n.has("job", "occupation", "position", "profession", "job_title"):
		return oneOf(jobs...), true
	case n.has("company", "organisation", "organization", "employer", "business"):
		return of(func(it *item) string { return pick(it.r, it.loc.companies) }), true
	case n.has("category"):
		return oneOf(categories...), true
	case n.has("sku", "code", "reference", "ref", "coupon", "serial", "barcode", "tracking"), n.has("order_number", "invoice_number", "number"):
		return of(func(it *item) string { return it.code(3) + "-" + it.code(5) }), true
	case n.has("description", "bio", "about", "body", "content", "summary", "notes", "note", "comment", "comments", "message", "details", "review", "text", "remark", "remarks", "excerpt"):
		return sometimes(10, of(func(it *item) string { return it.text(3) })), true
	case n.has("title", "subject", "headline"):
		return of(func(it *item) string {
			if kind == "title" || kind == "product" {
				return it.name
			}
			return pick(it.r, titles)
		}), true
	case isWhen(n):
		m, _ := when(n, c)
		return m, true
	case n.all == "id" || n.last() == "id":
		return of(uuid), n.all == "id"
	case n.has("name", "full_name", "fullname", "display_name", "label"):
		return of(func(it *item) string {
			if person && !n.has("label") && (kind == "person" || len(n.toks) > 1) {
				return it.first + " " + it.last
			}
			return it.name
		}), true
	case n.has("json", "meta", "metadata", "settings", "options", "payload", "data"):
		return of(func(*item) string { return "{}" }), true
	}
	return sometimes(20, of(func(it *item) string {
		s := pick(it.r, words)
		if it.try > 0 {
			s += " " + pick(it.r, words)
		}
		if it.try > 5 {
			s += " " + strconv.Itoa(it.r.IntN(1000))
		}
		return s
	})), false
}

func maxLen(c *db.Column) int {
	up := strings.ToUpper(c.Type)
	if m := size.FindStringSubmatch(up); m != nil && strings.Contains(up, "CHAR") {
		n, _ := strconv.Atoi(m[1])
		return n
	}
	return 0
}

// fit keeps text within the column's length
func fit(m makes, c *db.Column) makes {
	most := maxLen(c)
	if most == 0 {
		return m
	}
	return func(it *item) (string, bool) {
		s, null := m(it)
		r := []rune(s)
		if len(r) <= most {
			return s, null
		}
		if most <= 8 {
			return it.code(most), null
		}
		return strings.TrimSpace(string(r[:most])), null
	}
}

var (
	inList  = regexp.MustCompile("(?i)CHECK\\s*\\(+\\s*[\"`\\[]?([\\w$]+)[\"`\\]]?\\)?(?:::[\\w ]+)?\\s+IN\\s*\\(([^()]*)\\)")
	anyList = regexp.MustCompile(`(?i)CHECK\s*\(+\s*"?([\w$]+)"?\)?(?:::[\w ]+)?\s*=\s*ANY\s*\(+ARRAY\[([^\]]*)\]`)
	quoted  = regexp.MustCompile(`'((?:[^']|'')*)'`)
)

// allowed lists the values a CHECK in the table's definition allows for a column
func allowed(sql, column string) []string {
	for _, re := range []*regexp.Regexp{inList, anyList} {
		for _, m := range re.FindAllStringSubmatch(sql, -1) {
			if !strings.EqualFold(m[1], column) {
				continue
			}
			var out []string
			for _, q := range quoted.FindAllStringSubmatch(m[2], -1) {
				out = append(out, strings.ReplaceAll(q[1], "''", "'"))
			}
			if out == nil {
				for _, s := range strings.Split(m[2], ",") {
					if s = strings.TrimSpace(s); s != "" {
						out = append(out, s)
					}
				}
			}
			return out
		}
	}
	return nil
}

var plainLetters = strings.NewReplacer("ü", "u", "é", "e", "ö", "o", "ã", "a", "ç", "c", "Î", "I", "ñ", "n")

func ascii(s string) string {
	return strings.Map(func(r rune) rune {
		if r < unicode.MaxASCII && (unicode.IsLetter(r) || unicode.IsDigit(r)) {
			return unicode.ToLower(r)
		}
		return -1
	}, plainLetters.Replace(s))
}

func slug(s string) string {
	parts := strings.FieldsFunc(plainLetters.Replace(strings.ToLower(s)), func(r rune) bool { return r > unicode.MaxASCII || !unicode.IsLetter(r) && !unicode.IsDigit(r) })
	return strings.Join(parts, "-")
}

func capital(s string) string { return strings.ToUpper(s[:1]) + s[1:] }

package main

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
)

// ZONOS3 writes numbers as words before it speaks them, and knows plain ones, times, prices, percent and most units. What
// is in this file it does not know, or reads wrongly: "30 December" is "thirty December" for it, and v0.1.16 a noise.
// readable writes these in a way that it knows. What has two meanings stays as it is, and so does every other text,
// letter for letter. The words are English, as the voices are.
func readable(text string) string {
	text = phone.ReplaceAllStringFunc(text, spellPhone)
	text = dayMonth.ReplaceAllStringFunc(text, monthDay)
	words := strings.Split(text, " ")
	before := ""
	for i, word := range words {
		core := strings.TrimRight(strings.TrimLeft(word, "([{\"'“‘`*"), ".,;:!?)]}\"'”’`*…")
		if core != "" {
			at := strings.Index(word, core)
			words[i] = word[:at] + readWord(core, before) + word[at+len(core):]
		}
		before = core
	}
	return strings.Join(words, " ")
}

var (
	months   = []string{"January", "February", "March", "April", "May", "June", "July", "August", "September", "October", "November", "December"}
	dayMonth = regexp.MustCompile(`(?:^|[\s("'])(?:[0-9]{1,2} ?[-–] ?)?(?:[12][0-9]|3[01]|0?[1-9])(?:st|nd|rd|th)? (?:January|February|March|April|May|June|July|August|September|October|November|December|Jan|Feb|Mar|Apr|Jun|Jul|Aug|Sept?|Oct|Nov|Dec)\b(?:\.?,? (?:19|20)[0-9]{2}\b)?`)
	dayParts = regexp.MustCompile(`^([\s("']?)(?:([0-9]{1,2}) ?[-–] ?)?([0-9]{1,2})(?:st|nd|rd|th)? ([A-Z][a-z]+)(?:\.?,? ([0-9]{4}))?$`)
	phone    = regexp.MustCompile(`(?:^|[\s(])\+[0-9]{1,3}(?:[ -][0-9]{2,5}){2,5}\b|(?:^|[\s(])\+[0-9]{8,15}\b`)

	version  = regexp.MustCompile(`^(?:[vV]([0-9]{1,5}(?:\.[0-9]{1,5}){1,3})|v([0-9]{1,3}))(?:-([A-Za-z]+)[.-]?([0-9]*))?$`)
	dotted   = regexp.MustCompile(`^([0-9]{1,5}(?:\.[0-9]{1,5}){2,3})(?:-([A-Za-z]+)[.-]?([0-9]*)|:([0-9]{2,5}))?$`)
	thousand = regexp.MustCompile(`^[0-9]{1,3}(?:\.[0-9]{3})+$`)
	slashed  = regexp.MustCompile(`^([0-9]{1,2})/([0-9]{1,2})/((?:19|20)[0-9]{2})$`)
	moment   = regexp.MustCompile(`^([0-9]{4}-[0-9]{2}-[0-9]{2})T([0-9]{2}:[0-9]{2})(?::[0-9]{2}(?:\.[0-9]+)?)?(Z?)$`)
	number   = regexp.MustCompile(`^#([0-9]{1,7})$`)
	times    = regexp.MustCompile(`^([0-9]+(?:\.[0-9]+)?)[x×]$`)
	size     = regexp.MustCompile(`^([0-9]+)[x×]([0-9]+)$`)
	andMore  = regexp.MustCompile(`^([$€£]?[0-9][0-9,.]*)\+$`)
	clocks   = regexp.MustCompile(`^([0-9]{1,2}:[0-9]{2})[-–]([0-9]{1,2}:[0-9]{2})$`)
	fromTo   = regexp.MustCompile(`^([$€£]?)([0-9]{1,4})[-–]([$€£]?)([0-9]{1,4})(%|[A-Za-z]{1,4})?$`)
	many     = regexp.MustCompile(`^([0-9]+(?:\.[0-9]+)?)([kM])$`)
	decade   = regexp.MustCompile(`^(1[0-9]|20)([1-9])0s$`)
	amount   = regexp.MustCompile(`^[$€£]?[0-9][0-9.,]*([A-Za-z]{0,5})$`)
	unit     = regexp.MustCompile(`^[A-Za-z]{1,5}$`)
	place    = regexp.MustCompile(`^/?[A-Za-z0-9_-]+(?:[./@][A-Za-z0-9_-]+)*$`)
	runs     = regexp.MustCompile(`[A-Za-z]+|[0-9]+`)
)

// readWord is one word without the signs around it. before is the word that stands in front of it.
func readWord(w, before string) string {
	if rest, ok := strings.CutPrefix(strings.Replace(w, "≈", "~", 1), "~"); ok && amount.MatchString(strings.TrimSuffix(rest, "%")) {
		return "about " + readWord(rest, "about")
	}
	if m := version.FindStringSubmatch(w); m != nil {
		said := strings.ReplaceAll(m[1]+m[2], ".", " point ") + stage(m[3], m[4])
		if strings.EqualFold(before, "version") {
			return said
		}
		return "version " + said
	}
	if m := dotted.FindStringSubmatch(w); m != nil && !thousand.MatchString(w) {
		return readDotted(m)
	}
	if m := slashed.FindStringSubmatch(w); m != nil {
		month, day := toInt(m[1]), toInt(m[2])
		if month > 12 {
			month, day = day, month
		}
		said := date(m[3], month, day)
		if said == "" {
			return w
		}
		// 3/4 is one day in London and another one in New York.
		if day > 12 || day == month {
			return said
		}
		return m[1] + " slash " + m[2] + " slash " + m[3]
	}
	if m := moment.FindStringSubmatch(w); m != nil {
		if m[3] != "" {
			m[2] += " UTC"
		}
		return m[1] + " at " + m[2]
	}
	if m := number.FindStringSubmatch(w); m != nil {
		if strings.EqualFold(before, "number") {
			return m[1]
		}
		return "number " + m[1]
	}
	if m := times.FindStringSubmatch(w); m != nil {
		return m[1] + " times"
	}
	if m := size.FindStringSubmatch(w); m != nil {
		return m[1] + " by " + m[2]
	}
	if m := andMore.FindStringSubmatch(w); m != nil {
		return m[1] + " plus"
	}
	if m := clocks.FindStringSubmatch(w); m != nil {
		return m[1] + " to " + m[2]
	}
	if m := fromTo.FindStringSubmatch(w); m != nil && isRange(m[2], m[4]) {
		return m[1] + m[2] + " to " + m[3] + readWord(m[4]+m[5], "to")
	}
	if m := many.FindStringSubmatch(w); m != nil {
		return m[1] + map[string]string{"k": " thousand", "M": " million"}[m[2]]
	}
	if m := decade.FindStringSubmatch(w); m != nil {
		return m[1] + " " + []string{"tens", "twenties", "thirties", "forties", "fifties", "sixties", "seventies", "eighties", "nineties"}[toInt(m[2])-1]
	}
	if said := measure(w, before); said != "" {
		return said
	}
	if said := where(w); said != "" {
		return said
	}
	if w == "&" {
		return "and"
	}
	return w
}

// readDotted is what has three numbers or four: a date, an address or a version.
func readDotted(m []string) string {
	parts := strings.Split(m[1], ".")
	if len(parts) == 3 && m[2] == "" && m[4] == "" {
		for _, one := range [][3]string{{parts[2], parts[1], parts[0]}, {parts[0], parts[1], parts[2]}} {
			if said := date(one[0], toInt(one[1]), toInt(one[2])); said != "" {
				return said
			}
		}
	}
	if len(parts) == 4 && m[2] == "" && !slices.ContainsFunc(parts, func(p string) bool { return toInt(p) > 255 }) {
		said := strings.Join(parts, " dot ")
		if m[4] != "" {
			said += ", port " + m[4]
		}
		return said
	}
	said := strings.Join(parts, " point ") + stage(m[2], m[3])
	if m[4] != "" {
		said += ", port " + m[4]
	}
	return said
}

// stage is what follows a version: beta 2.
func stage(name, n string) string {
	if name == "" {
		return ""
	}
	return strings.TrimRight(" "+spell(name)+" "+n, " ")
}

// date is empty when there is no such day.
func date(year string, month, day int) string {
	if len(year) != 4 || year[:2] != "19" && year[:2] != "20" || month < 1 || month > 12 || day < 1 || day > 31 {
		return ""
	}
	return months[month-1] + " " + strconv.Itoa(day) + ", " + year
}

// monthDay turns a day and its month around, because the engine says "December thirtieth", but "thirty December".
func monthDay(s string) string {
	m := dayParts.FindStringSubmatch(s)
	if m == nil {
		return s
	}
	i := slices.IndexFunc(months, func(name string) bool { return strings.HasPrefix(name, m[4][:3]) })
	said := m[1] + months[i] + " "
	if m[2] != "" {
		said += m[2] + " to "
	}
	said += strconv.Itoa(toInt(m[3]))
	if m[5] != "" {
		said += ", " + m[5]
	}
	return said
}

func spellPhone(s string) string {
	at := strings.IndexByte(s, '+')
	groups := strings.FieldsFunc(s[at+1:], func(r rune) bool { return r == ' ' || r == '-' })
	if n := len(strings.Join(groups, "")); n < 8 || n > 15 {
		return s
	}
	for i, g := range groups {
		groups[i] = strings.Join(strings.Split(g, ""), " ")
	}
	return s[:at] + "plus " + strings.Join(groups, ", ")
}

// isRange: 3-4 and 10-20, but not 555-1234, 24-7 or 007-008.
func isRange(from, to string) bool {
	if len(from) > 1 && from[0] == '0' || to[0] == '0' || len(from) == 3 && len(to) == 4 && toInt(to)%10 != 0 {
		return false
	}
	return toInt(from) < toInt(to)
}

var (
	units = map[string]string{
		"kbit": "kilobits", "Mbit": "megabits", "Gbit": "gigabits",
		"kbps": "kilobits per second", "Mbps": "megabits per second", "Gbps": "gigabits per second",
	}
	per = map[string]string{
		"s": "second", "sec": "second", "second": "second", "min": "minute", "minute": "minute", "h": "hour", "hr": "hour", "hour": "hour",
		"d": "day", "day": "day", "week": "week", "mo": "month", "month": "month", "yr": "year", "year": "year",
	}
)

// measure is a unit of a number: the one that stands in front of it, or that it is one word with.
func measure(w, before string) string {
	what, time, ok := strings.Cut(w, "/")
	m := amount.FindStringSubmatch(what)
	if m == nil && (!unit.MatchString(what) || !amount.MatchString(before)) {
		return ""
	}
	name := what
	if m != nil {
		name = m[1]
	}
	long := units[name]
	if ok && per[time] == "" || !ok && long == "" {
		return ""
	}
	if long != "" {
		if what = strings.TrimSuffix(what, name); what != "" {
			what += " "
		}
		what += long
	}
	if ok {
		what += " per " + per[time]
	}
	return what
}

var (
	// files and hosts are the endings by which one sees that a point is no full stop.
	files = strings.Fields(`go rs py js ts tsx jsx json yaml yml toml md txt sh sql html css csv pdf png jpg jpeg svg gif mp3 mp4 wav opus zip gz tgz tar
		ipa apk pkg dmg exe log conf cfg ini lock proto tf java kt swift rb php cpp xml env plist docx xlsx pptx`)
	hosts = strings.Fields("com org net io dev app ai cloud gov edu info")
	// spelled are said letter by letter.
	spelled = strings.Fields("rs py js ts md sh sql html css csv pdf png jpg svg gif mp gz tgz ipa apk pkg dmg cfg tf kt php cpp xml io ai rc poc api url http https www")
)

func spell(word string) string {
	if slices.Contains(spelled, strings.ToLower(word)) {
		return strings.Join(strings.Split(strings.ToUpper(word), ""), " ")
	}
	return word
}

// where is the name of a file, or an address in the web.
func where(w string) string {
	rest, isLink := strings.CutPrefix(w, "https://")
	if !isLink {
		rest, isLink = strings.CutPrefix(w, "http://")
	}
	rest, n, _ := strings.Cut(strings.TrimSuffix(rest, "/"), ":")
	if !place.MatchString(rest) || strings.Trim(n, "0123456789") != "" {
		return ""
	}
	host, _, _ := strings.Cut(rest, "/")
	ends := func(s string, known []string) bool {
		at := strings.LastIndexByte(s, '.')
		return at > 0 && slices.Contains(known, s[at+1:])
	}
	isHost := isLink || ends(host, hosts)
	if !isHost && !ends(rest, files) {
		return ""
	}
	var said []string
	from := 0
	for i := 0; i <= len(rest); i++ {
		if i < len(rest) && !strings.ContainsRune("./@_-", rune(rest[i])) {
			continue
		}
		for _, run := range runs.FindAllString(rest[from:i], -1) {
			said = append(said, spell(run))
		}
		if i < len(rest) {
			if name := map[byte]string{'.': "dot", '/': "slash", '@': "at"}[rest[i]]; name != "" {
				said = append(said, name)
			}
		}
		from = i + 1
	}
	if n != "" && isHost {
		said = append(said, "port", n)
	} else if n != "" {
		said = append(said, "line", n)
	}
	return strings.Join(said, " ")
}

func toInt(s string) int {
	n, _ := strconv.Atoi(strings.TrimFunc(s, func(r rune) bool { return !unicode.IsDigit(r) }))
	return n
}

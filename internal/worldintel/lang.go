package worldintel

import (
	"strings"
	"unicode"
)

var (
	englishStopwords = map[string]struct{}{
		"the": {}, "and": {}, "for": {}, "with": {}, "from": {}, "that": {}, "this": {},
		"have": {}, "will": {}, "says": {}, "said": {}, "after": {}, "amid": {}, "over": {},
		"into": {}, "are": {}, "has": {}, "was": {}, "were": {}, "been": {}, "not": {},
		"but": {}, "its": {}, "new": {}, "more": {}, "than": {}, "about": {}, "could": {},
		"would": {}, "market": {}, "markets": {}, "price": {}, "rates": {}, "fed": {},
	}
	nonEnglishStopwords = map[string]string{
		// Spanish
		"el": "es", "la": "es", "los": "es", "las": "es", "del": "es", "para": "es",
		"por": "es", "con": "es", "que": "es", "una": "es", "sobre": "es", "entre": "es",
		"según": "es", "más": "es", "tras": "es", "ante": "es", "contra": "es", "como": "es",
		"sus": "es", "sin": "es", "banco": "es", "inflación": "es",
		// French
		"les": "fr", "des": "fr", "pour": "fr", "dans": "fr", "avec": "fr", "sur": "fr",
		"une": "fr", "est": "fr", "sont": "fr", "après": "fr", "être": "fr", "aux": "fr",
		"selon": "fr", "cette": "fr", "mais": "fr", "banque": "fr",
		// German
		"der": "de", "die": "de", "das": "de", "und": "de", "für": "de", "mit": "de",
		"auf": "de", "ist": "de", "über": "de", "nach": "de", "von": "de", "bei": "de",
		"zum": "de", "zur": "de", "nicht": "de", "sich": "de",
		// Portuguese
		"não": "pt", "dos": "pt", "pelo": "pt", "pela": "pt", "também": "pt", "após": "pt", "são": "pt", "com": "pt",
		// Turkish
		"için": "tr", "ile": "tr", "bir": "tr", "olarak": "tr", "göre": "tr", "olan": "tr",
		"ancak": "tr", "sonra": "tr", "daha": "tr", "kadar": "tr",
		// Italian
		"della": "it", "delle": "it", "degli": "it", "nella": "it", "sono": "it", "dopo": "it",
		"anche": "it", "contro": "it", "verso": "it",
	}
)

// DetectHeadlineLanguage performs fast, zero-dependency script and function-word
// classification on a headline + optional summary, returning "en" or an ISO 639-1 code.
func DetectHeadlineLanguage(title, summary string) string {
	text := strings.TrimSpace(title)
	if text == "" {
		text = strings.TrimSpace(summary)
	}
	if text == "" {
		return "en"
	}

	var (
		latinCount    int
		cyrillicCount int
		arabicCount   int
		cjkCount      int
		hangulCount   int
		kanaCount     int
		hebrewCount   int
		greekCount    int
		devanCount    int
		thaiCount     int
		turkishMarks  int
	)
	for _, r := range text {
		switch {
		case unicode.In(r, unicode.Cyrillic):
			cyrillicCount++
		case unicode.In(r, unicode.Arabic):
			arabicCount++
		case unicode.In(r, unicode.Hangul):
			hangulCount++
		case unicode.In(r, unicode.Hiragana, unicode.Katakana):
			kanaCount++
		case unicode.In(r, unicode.Han):
			cjkCount++
		case unicode.In(r, unicode.Hebrew):
			hebrewCount++
		case unicode.In(r, unicode.Greek):
			greekCount++
		case unicode.In(r, unicode.Devanagari):
			devanCount++
		case unicode.In(r, unicode.Thai):
			thaiCount++
		case unicode.In(r, unicode.Latin):
			latinCount++
			switch r {
			case 'ğ', 'Ğ', 'ş', 'Ş', 'ı', 'İ':
				turkishMarks++
			}
		}
	}

	nonLatin := cyrillicCount + arabicCount + cjkCount + hangulCount + kanaCount + hebrewCount + greekCount + devanCount + thaiCount
	if nonLatin >= 3 && nonLatin*3 >= latinCount {
		switch {
		case kanaCount >= 2:
			return "ja"
		case hangulCount >= 2:
			return "ko"
		case cyrillicCount >= 3:
			return "ru"
		case arabicCount >= 3:
			return "ar"
		case cjkCount >= 3:
			return "zh"
		case hebrewCount >= 3:
			return "he"
		case greekCount >= 3:
			return "el"
		case devanCount >= 3:
			return "hi"
		case thaiCount >= 3:
			return "th"
		}
	}

	if turkishMarks >= 2 {
		return "tr"
	}

	// Latin-script stopword voting across title (+ summary when title is short).
	sample := strings.ToLower(title)
	if len(sample) < 64 && summary != "" {
		sample += " " + strings.ToLower(summary)
	}
	words := strings.FieldsFunc(sample, func(r rune) bool {
		return !unicode.IsLetter(r)
	})
	enHits := 0
	langHits := map[string]int{}
	bestLang := ""
	bestHits := 0
	for _, w := range words {
		if len(w) < 2 {
			continue
		}
		if _, ok := englishStopwords[w]; ok {
			enHits++
		}
		if code, ok := nonEnglishStopwords[w]; ok {
			langHits[code]++
			if langHits[code] > bestHits {
				bestHits = langHits[code]
				bestLang = code
			}
		}
	}
	if bestHits >= 2 && bestHits > enHits {
		return bestLang
	}
	return "en"
}

// MatchesLanguageFilter evaluates a requested language filter ("", "all", "en", or ISO code)
// against headline text.
func MatchesLanguageFilter(langFilter, title, summary string) bool {
	f := strings.ToLower(strings.TrimSpace(langFilter))
	if f == "" || f == "all" {
		return true
	}
	return DetectHeadlineLanguage(title, summary) == f
}

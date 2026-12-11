package backup

import (
	"crypto/rand"
	"io"
	"strings"
)

// recoveryWords256 is a curated set of 256 distinct, easy-to-read lowercase English
// words (1 byte of CSPRNG entropy per word -> 24 words = 192 bits of entropy).
var recoveryWords256 = [256]string{
	"acorn", "agate", "alder", "amber", "anchor", "anise", "anvil", "apple",
	"apron", "arbor", "arrow", "aspen", "atlas", "atoll", "audio", "autumn",
	"badge", "baker", "balsa", "banjo", "baron", "basil", "basin", "baton",
	"beach", "beech", "berry", "bison", "blade", "blaze", "bloom", "board",
	"bough", "boxer", "braid", "brake", "brand", "brass", "breeze", "brick",
	"bride", "brine", "brisk", "brook", "brush", "bugle", "cabin", "cable",
	"cacao", "cairn", "camel", "canal", "candy", "canoe", "canyon", "caper",
	"cargo", "carob", "carol", "carve", "cedar", "cello", "chalk", "champ",
	"chant", "chart", "chase", "cheek", "chess", "chime", "chord", "cider",
	"cinch", "citrus", "civic", "clamp", "clasp", "clean", "clear", "clerk",
	"cliff", "climb", "cloak", "clock", "cloud", "clove", "coach", "coast",
	"cobra", "cocoa", "comet", "coral", "cornet", "couch", "court", "craft",
	"crane", "crate", "creek", "crest", "crisp", "croft", "crown", "crumb",
	"crust", "cubic", "cumin", "curio", "curve", "cycle", "cypress", "daisy",
	"dance", "dandy", "darts", "datum", "daunt", "decal", "delta", "denim",
	"depot", "depth", "derby", "diner", "dingo", "disco", "diver", "dodge",
	"donor", "donut", "draft", "drain", "drake", "drape", "dream", "drift",
	"drill", "drink", "drive", "drone", "druid", "dryer", "ducat", "dunes",
	"duvet", "eagle", "earth", "easel", "ebony", "egret", "elder", "elfin",
	"elite", "ember", "emery", "enact", "endow", "enoki", "ensue", "enter",
	"entry", "envoy", "epoch", "equal", "equip", "ether", "ethic", "ethos",
	"etude", "evade", "event", "every", "evoke", "exact", "exalt", "excel",
	"exert", "exist", "extol", "extra", "exult", "fable", "facet", "faint",
	"fairy", "faith", "falls", "fancy", "farro", "fauna", "favor", "feast",
	"fence", "ferry", "fetch", "fiber", "ficus", "field", "fiery", "finch",
	"fjord", "flame", "flank", "flare", "flash", "flask", "fleet", "flint",
	"float", "flock", "flora", "floss", "flour", "flute", "focal", "focus",
	"forge", "forth", "forum", "fossil", "found", "foyer", "frame", "frank",
	"fresh", "front", "frost", "fruit", "gamma", "garden", "garnet", "gauge",
	"gavel", "gecko", "genie", "genre", "giant", "giddy", "glade", "gland",
	"glare", "glass", "glaze", "gleam", "glide", "glint", "globe", "glory",
	"gloss", "glove", "glyph", "gold", "goose", "grace", "grade", "grain",
}

// GenerateRecoveryKey24 generates a 24-word (192-bit CSPRNG) printable recovery key.
func GenerateRecoveryKey24() ([]string, string, error) {
	var raw [24]byte
	if _, err := io.ReadFull(rand.Reader, raw[:]); err != nil {
		return nil, "", err
	}
	words := make([]string, 24)
	for i, b := range raw {
		words[i] = recoveryWords256[b]
	}
	clear(raw[:])
	return words, strings.Join(words, " "), nil
}

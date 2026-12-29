package seed

import (
	"math/rand/v2"
	"strings"
)

const (
	madeUpTexts        = 600
	madeUpSubjectWords = 5
	// The words of a body, near the archive's own lengths.
	leastMadeUpWords = 20
	mostMadeUpWords  = 419

	// A word is two to four pairs of one of each.
	consonants = "bdfgklmnprstvz"
	vowels     = "aeiou"
)

// madeUpWords returns the source of [MadeUpWords], the same on every read.
func madeUpWords() Source {
	return Source{Read: func() ([]Text, error) { return makeUpTexts(), nil }}
}

func makeUpTexts() []Text {
	r := rand.New(random(0, "made-up words", 0))
	words := func(count int) string {
		made := make([]string, count)
		for i := range made {
			var word strings.Builder
			for range 2 + r.IntN(3) {
				word.WriteByte(consonants[r.IntN(len(consonants))])
				word.WriteByte(vowels[r.IntN(len(vowels))])
			}
			made[i] = word.String()
		}
		return strings.Join(made, " ")
	}
	texts := make([]Text, madeUpTexts)
	for i := range texts {
		texts[i] = Text{Subject: words(madeUpSubjectWords), Body: words(leastMadeUpWords + r.IntN(mostMadeUpWords-leastMadeUpWords+1))}
	}
	return texts
}

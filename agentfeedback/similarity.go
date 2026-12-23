package agentfeedback

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"maps"
	"math"
	"slices"
	"strings"
	"unicode"

	"github.com/pantafive/gitika/forge"
	"github.com/pantafive/gitika/watch"
)

const similarThreshold = 0.70

type feature struct {
	Token  uint64  `json:"token"`
	Weight float64 `json:"weight"`
}

type profile struct {
	Sample       Sample    `json:"sample"`
	Vector       []feature `json:"vector,omitempty"`
	CheckOutcome string    `json:"checkOutcome,omitempty"`
	FirstLine    string    `json:"firstLine,omitempty"`
	Template     string    `json:"template,omitempty"`
}

type corpus struct {
	Account    forge.AccountID
	Repository string
	TopicType  watch.TopicType
	Kind       watch.Kind
	Check      string
	Workflow   string
	Outcome    string
}

func (p profile) corpus() corpus {
	topic := p.Sample.Topic
	group := corpus{Account: topic.Account, Repository: foldRepository(topic.Repository), TopicType: topic.Type, Kind: p.Sample.Kind}
	if p.Sample.Kind == watch.KindCheckFailed || p.Sample.Kind == watch.KindChecksPassed {
		// Forge events encode the exact check name and outcome in the summary.
		group.Check = strings.TrimSpace(p.Sample.Summary)
		group.Workflow = strings.TrimSpace(p.Sample.Title)
		group.Outcome = p.CheckOutcome
	}
	return group
}

func profileFor(event watch.Event) profile {
	sample := Sample{
		Topic: event.Topic, Kind: event.Kind, Actor: event.Actor, Author: event.Author, Title: event.Title,
		Summary: event.Summary, URL: event.URL, At: event.At,
	}
	var outcome string
	if end := strings.LastIndexByte(event.ID, ':'); event.Kind == watch.KindCheckFailed && end >= 0 {
		outcome = event.ID[end+1:]
	}
	content := strings.TrimSpace(event.Body)
	if content == "" {
		switch event.Kind {
		case watch.KindComment, watch.KindReview, watch.KindReviewComment:
			// The same subject title on two comments is no evidence that their text is related.
		default:
			content = event.Summary + " " + event.Title
		}
	}
	var firstLine, template string
	switch {
	case event.Kind == watch.KindComment && event.Actor.IsBot:
		firstLine, _, _ = strings.Cut(event.Body, "\n")
		firstLine = strings.TrimSuffix(firstLine, "\r")
		if len(firstLine) > 160 {
			firstLine = ""
		}
		template = eventTemplate(event.Body)
	case event.Kind == watch.KindCommits:
		template = eventTemplate(event.Summary + "\n" + event.Body)
	}
	return profile{Sample: sample, Vector: textVector(content), CheckOutcome: outcome, FirstLine: firstLine, Template: template}
}

func eventTemplate(body string) string {
	if body == "" || len(body) > 12288 || strings.ContainsRune(body, 0) {
		return ""
	}
	words := strings.Fields(strings.ToLower(body))
	for i := 1; i < len(words); i++ {
		number := strings.Trim(words[i], "#.,:;()[]")
		if number != "" && runNumber(words[i-1], number) {
			words[i] = strings.Replace(words[i], number, "\x00", 1)
		}
	}
	digest := sha256.Sum256([]byte(strings.Join(words, " ")))
	return hex.EncodeToString(digest[:])
}

func (p profile) similarity(other profile) float64 {
	if p.corpus() != other.corpus() {
		return 0
	}
	if p.Sample.Kind == watch.KindCheckFailed && strings.TrimSpace(p.Sample.Summary) == "" {
		return 0
	}
	return cosine(p.Vector, other.Vector)
}

// textVector stores a bounded bag of words without retaining the forge body.
func textVector(content string) []feature {
	const maxBytes, maxTerms = 12288, 192
	words := strings.FieldsFunc(strings.ToLower(content[:min(len(content), maxBytes)]), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsNumber(r)
	})
	counts := make(map[uint64]int, min(len(words), maxTerms))
	for i, word := range words {
		if commonWord(word) || (i > 0 && runNumber(words[i-1], word)) {
			continue
		}
		hash := sha256.Sum256([]byte(word))
		token := binary.BigEndian.Uint64(hash[:8])
		if len(counts) < maxTerms || counts[token] > 0 {
			counts[token] = min(3, counts[token]+1)
		}
	}
	var squared int
	for _, count := range counts {
		squared += count * count
	}
	length := math.Sqrt(float64(squared))
	vector := make([]feature, 0, len(counts))
	for _, token := range slices.Sorted(maps.Keys(counts)) {
		vector = append(vector, feature{Token: token, Weight: float64(counts[token]) / length})
	}
	return vector
}

func runNumber(previous, word string) bool {
	switch previous {
	case "build", "job", "run":
		return strings.IndexFunc(word, func(r rune) bool { return !unicode.IsDigit(r) }) == -1
	default:
		return false
	}
}

func commonWord(word string) bool {
	switch word {
	case "a", "an", "and", "are", "as", "at", "be", "been", "by", "for", "from", "has", "have", "http", "https",
		"i", "in", "is", "it", "of", "on", "or", "our", "that", "the", "this", "to", "was", "were", "will", "with", "you":
		return true
	default:
		return false
	}
}

func cosine(a, b []feature) float64 {
	var score float64
	left, right := 0, 0
	for left < len(a) && right < len(b) {
		switch {
		case a[left].Token < b[right].Token:
			left++
		case a[left].Token > b[right].Token:
			right++
		default:
			score += a[left].Weight * b[right].Weight
			left++
			right++
		}
	}
	return min(1, score)
}

package decision

import (
	"math"
	"testing"
	"time"
)

func FuzzClassifyParserAndFallback(f *testing.F) {
	f.Add([]byte(`{"answers":{"q1":{"type":"noul","noul":0.75},"q2":{"type":"choice","choice":"bullish","confidence":0.7},"q3":{"type":"score","score":2,"confidence":0.6}}}`))
	f.Add([]byte(`{"q1":{"noul":0.5},"q2":{"choice":"bearish"},"q3":{"score":3}}`))
	f.Add([]byte(`not json`))

	req := EvaluateRequest{
		State: "fuzz state",
		Questions: map[string]QuestionSpec{
			"q1": {Type: TypeNoul, Instructions: "Urgent market shift"},
			"q2": {Type: TypeChoice, Choices: []string{"bullish", "bearish"}},
			"q3": {Type: TypeScore, Rubric: []string{"low", "mid", "high"}},
		},
	}

	f.Fuzz(func(t *testing.T, data []byte) {
		res, err := ParseClassifyJSON(string(data), req, "fuzz", "test-model", time.Now())
		if err == nil {
			for _, a := range res.Answers {
				if math.IsNaN(a.Confidence) || math.IsInf(a.Confidence, 0) {
					t.Fatalf("non-finite confidence: %+v", a)
				}
				if a.Noul != nil && (math.IsNaN(*a.Noul) || math.IsInf(*a.Noul, 0)) {
					t.Fatalf("non-finite noul: %+v", a)
				}
			}
		}

		if len(data) > 0 && len(data) < 2048 {
			_, _ = EvaluateFallback(EvaluateRequest{
				State:     string(data),
				Questions: req.Questions,
			}, time.Now())
		}
	})
}

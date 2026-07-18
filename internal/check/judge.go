package check

import (
	"context"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/rbumg/evalgate/internal/config"
	"github.com/rbumg/evalgate/internal/llm"
)

const judgeSystem = "You are a careful, impartial evaluator of model outputs. " +
	"You follow the rubric exactly and reply with only the requested JSON object."

// pointwiseJudge asks a judge model to rate one response 1-5 against a rubric.
type pointwiseJudge struct {
	judge    llm.Chatter
	rubric   string
	input    string
	minScore int
}

func (p *pointwiseJudge) Type() string { return "llm_judge" }

func (p *pointwiseJudge) Score(ctx context.Context, response string) (Result, error) {
	prompt := fmt.Sprintf(`Rate the RESPONSE against the RUBRIC on an integer scale from 1 (worst) to 5 (best).
Judge only what the rubric asks. Do not reward length, style, or confidence.
Reply with only a JSON object of the form {"score": N}.

RUBRIC:
%s

INPUT:
%s

RESPONSE:
%s`, p.rubric, p.input, response)

	out, err := p.judge.Chat(ctx, []config.Message{
		{Role: "system", Content: judgeSystem},
		{Role: "user", Content: prompt},
	})
	if err != nil {
		return Result{}, fmt.Errorf("llm_judge: %w", err)
	}
	n, err := parseJudgeScore(out)
	if err != nil {
		return Result{}, fmt.Errorf("llm_judge: %w", err)
	}
	return Result{
		Type:   "llm_judge",
		Score:  float64(n-1) / 4,
		Pass:   n >= p.minScore,
		Detail: fmt.Sprintf("judge score %d/5 (min %d)", n, p.minScore),
	}, nil
}

var scoreRe = regexp.MustCompile(`"score"\s*:\s*([0-9]+)`)
var bareScoreRe = regexp.MustCompile(`\b([1-5])\b`)

func parseJudgeScore(s string) (int, error) {
	m := scoreRe.FindStringSubmatch(s)
	if m == nil {
		m = bareScoreRe.FindStringSubmatch(s)
	}
	if m == nil {
		return 0, fmt.Errorf("could not parse score from judge reply %q", truncate(s, 200))
	}
	n, err := strconv.Atoi(m[1])
	if err != nil || n < 1 || n > 5 {
		return 0, fmt.Errorf("judge score %q out of range 1..5", m[1])
	}
	return n, nil
}

// pairwiseJudge compares the candidate response against the recorded baseline
// response. The comparison runs twice with the presentation order swapped; the
// candidate only wins (or loses) if the judge agrees in both orders. Split or
// tied verdicts count as a tie, which is broken toward the baseline: a tie is
// "no regression", never "improvement".
type pairwiseJudge struct {
	judge    llm.Chatter
	rubric   string
	input    string
	baseline string
}

func (p *pairwiseJudge) Type() string { return "llm_judge_pairwise" }

func (p *pairwiseJudge) Score(ctx context.Context, response string) (Result, error) {
	if strings.TrimSpace(p.baseline) == "" {
		return Result{
			Type:   "llm_judge_pairwise",
			Score:  1,
			Pass:   true,
			Detail: "skipped: no baseline response recorded (run --update-baseline first)",
		}, nil
	}

	v1, err := p.ask(ctx, response, p.baseline) // candidate is A
	if err != nil {
		return Result{}, fmt.Errorf("llm_judge_pairwise: %w", err)
	}
	v2, err := p.ask(ctx, p.baseline, response) // candidate is B
	if err != nil {
		return Result{}, fmt.Errorf("llm_judge_pairwise: %w", err)
	}

	candidateWins := v1 == "A" && v2 == "B"
	baselineWins := v1 == "B" && v2 == "A"
	switch {
	case candidateWins:
		return Result{Type: "llm_judge_pairwise", Score: 1, Pass: true,
			Detail: "candidate preferred in both orders"}, nil
	case baselineWins:
		return Result{Type: "llm_judge_pairwise", Score: 0, Pass: false,
			Detail: "baseline preferred in both orders"}, nil
	default:
		return Result{Type: "llm_judge_pairwise", Score: 0.5, Pass: true,
			Detail: fmt.Sprintf("tie (verdicts: %s/%s; ties break toward baseline)", v1, v2)}, nil
	}
}

func (p *pairwiseJudge) ask(ctx context.Context, a, b string) (string, error) {
	prompt := fmt.Sprintf(`Two responses to the same input are shown below. Decide which better satisfies the RUBRIC.
Judge only what the rubric asks. Do not reward length, style, or confidence.
If they are equally good, answer "tie".
Reply with only a JSON object of the form {"winner": "A"} or {"winner": "B"} or {"winner": "tie"}.

RUBRIC:
%s

INPUT:
%s

RESPONSE A:
%s

RESPONSE B:
%s`, p.rubric, p.input, a, b)

	out, err := p.judge.Chat(ctx, []config.Message{
		{Role: "system", Content: judgeSystem},
		{Role: "user", Content: prompt},
	})
	if err != nil {
		return "", err
	}
	return parseVerdict(out)
}

var verdictRe = regexp.MustCompile(`(?i)"winner"\s*:\s*"(A|B|tie)"`)

func parseVerdict(s string) (string, error) {
	m := verdictRe.FindStringSubmatch(s)
	if m == nil {
		switch strings.ToUpper(strings.TrimSpace(s)) {
		case "A":
			return "A", nil
		case "B":
			return "B", nil
		case "TIE":
			return "tie", nil
		}
		return "", fmt.Errorf("could not parse verdict from judge reply %q", truncate(s, 200))
	}
	v := m[1]
	if strings.EqualFold(v, "tie") {
		return "tie", nil
	}
	return strings.ToUpper(v), nil
}

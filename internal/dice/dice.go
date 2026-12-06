// Package dice evaluates tabletop dice expressions such as "2d6+1d4+3".
package dice

import (
	"errors"
	"fmt"
	"math/rand/v2"
	"strconv"
	"strings"
)

const (
	// DefaultMaxCount is the default upper bound on dice count per term.
	DefaultMaxCount = 100
	// DefaultMaxSides is the default upper bound on sides per die for agent tools.
	DefaultMaxSides = 1000
	// MacroMaxSides allows large-sided dice used by SillyTavern {{roll}} macros (e.g. 1d999999).
	MacroMaxSides = 1_000_000_000
)

// Result holds the total and human-readable breakdown of a dice roll.
type Result struct {
	Total   int
	Summary string
}

// Eval parses and evaluates expr with the given count/side bounds.
// Zero or negative maxCount/maxSides fall back to DefaultMaxCount/DefaultMaxSides.
// If randIntN is nil, math/rand/v2.IntN is used.
func Eval(expr string, maxCount, maxSides int, randIntN func(int) int) (Result, error) {
	if maxCount <= 0 {
		maxCount = DefaultMaxCount
	}
	if maxSides <= 0 {
		maxSides = DefaultMaxSides
	}
	if randIntN == nil {
		randIntN = rand.IntN
	}

	cleaned := strings.ReplaceAll(strings.TrimSpace(expr), " ", "")
	if cleaned == "" {
		return Result{}, errors.New("骰子表达式不能为空")
	}

	var terms []string
	start := 0
	for i := 0; i < len(cleaned); i++ {
		if (cleaned[i] == '+' || cleaned[i] == '-') && i > start {
			terms = append(terms, cleaned[start:i])
			start = i
		}
	}
	terms = append(terms, cleaned[start:])

	var details []string
	total := 0
	hasDice := false

	for _, term := range terms {
		sign := 1
		body := term
		if strings.HasPrefix(body, "+") {
			body = body[1:]
		} else if strings.HasPrefix(body, "-") {
			sign = -1
			body = body[1:]
		}
		if body == "" {
			return Result{}, fmt.Errorf("无效的骰子表达式 %q", expr)
		}

		lower := strings.ToLower(body)
		if idx := strings.IndexByte(lower, 'd'); idx >= 0 {
			hasDice = true
			nStr := lower[:idx]
			mStr := lower[idx+1:]
			n := 1
			if nStr != "" {
				var err error
				n, err = strconv.Atoi(nStr)
				if err != nil || n <= 0 || n > maxCount {
					return Result{}, fmt.Errorf("骰子数量须在 1 到 %d 之间：%q", maxCount, term)
				}
			}
			m, err := strconv.Atoi(mStr)
			if err != nil || m <= 0 || m > maxSides {
				return Result{}, fmt.Errorf("骰子面数须在 1 到 %d 之间：%q", maxSides, term)
			}

			rolls := make([]string, n)
			sum := 0
			for i := 0; i < n; i++ {
				v := randIntN(m) + 1
				sum += v
				rolls[i] = strconv.Itoa(v)
			}
			total += sign * sum
			prefix := ""
			if sign < 0 {
				prefix = "-"
			}
			details = append(details, fmt.Sprintf("%s%dd%d=[%s]", prefix, n, m, strings.Join(rolls, ", ")))
		} else {
			k, err := strconv.Atoi(body)
			if err != nil {
				return Result{}, fmt.Errorf("无法解析项 %q", term)
			}
			total += sign * k
			if sign < 0 {
				details = append(details, fmt.Sprintf("-%d", k))
			} else {
				details = append(details, fmt.Sprintf("+%d", k))
			}
		}
	}

	if !hasDice {
		return Result{}, fmt.Errorf("表达式 %q 中缺少骰子项（例如 NdM）", expr)
	}
	return Result{
		Total:   total,
		Summary: fmt.Sprintf("投掷 %s：%s，总和 = %d", cleaned, strings.Join(details, " "), total),
	}, nil
}

//nolint:testpackage
package dice

import (
	"regexp"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
)

func TestCocLuckyExactPhraseAndOneUsePerSender(t *testing.T) {
	cards := &cocLuckyCards{}
	msg := &Message{Sender: SenderBase{UserID: "QQ:1"}}
	roll := func(n int64) int64 { return n }
	for _, text := range []string{"COC", "c0c", ".C0C", "hello C0C", "C0C\nhello"} {
		msg.Message = text
		cards.observe(nil, msg)
		if cards.take("QQ:1", 5, roll) != -1 {
			t.Fatalf("unexpected trigger: %q", text)
		}
	}
	msg.Message = "C0C"
	cards.observe(nil, msg)
	cards.observe(nil, msg)
	if cards.take("QQ:2", 5, roll) != -1 || cards.take("QQ:1", 0, roll) != -1 {
		t.Fatal("other sender or empty request consumed a use")
	}
	if got := cards.take("QQ:1", 5, roll); got != 4 {
		t.Fatalf("chosen card = %d, want last card", got)
	}
	if cards.take("QQ:1", 5, roll) != -1 {
		t.Fatal("repeated phrase stacked uses")
	}
}

func TestCocLuckyConcurrentRequestsConsumeOnce(t *testing.T) {
	cards := &cocLuckyCards{}
	cards.observe(nil, &Message{Message: "C0C", Sender: SenderBase{UserID: "QQ:1"}})
	var consumed atomic.Int32
	var workers sync.WaitGroup
	for range 32 {
		workers.Go(func() {
			if cards.take("QQ:1", 5, func(int64) int64 { return 3 }) == 2 {
				consumed.Add(1)
			}
		})
	}
	workers.Wait()
	if consumed.Load() != 1 {
		t.Fatalf("consumed %d times", consumed.Load())
	}
}

func TestCocLuckyExpressionsUseRealEvaluator(t *testing.T) {
	ctx, cleanup := newPlayerObjectTestCtx(t, "coc7", nil)
	defer cleanup()
	attributes := regexp.MustCompile(`(?:力量|敏捷|意志|体质|外貌|教育|体型|智力|幸运):(\d+)`)
	for _, mode := range []int64{1, 2} {
		text := cocLuckyExpression(cocCardExpression, func(int64) int64 { return mode })
		result := ctx.EvalFString(text, nil)
		if result.vm.Error != nil {
			t.Fatal(result.vm.Error)
		}
		matches := attributes.FindAllStringSubmatch(result.ToString(), -1)
		if len(matches) != 9 {
			t.Fatalf("attribute count %d: %s", len(matches), result.ToString())
		}
		for _, match := range matches {
			value, _ := strconv.Atoi(match[1])
			if value < 75 || value > 90 || value%5 != 0 || (mode == 1 && value != 90) {
				t.Fatalf("invalid high attribute %d for mode %d", value, mode)
			}
		}
	}
}

func TestCocLuckyRealCommandChoosesOneOfFiveAndThenExpires(t *testing.T) {
	ctx, cleanup := newPlayerObjectTestCtx(t, "coc7", nil)
	defer cleanup()
	ext := ctx.Dice.ExtFind("coc7", false)
	msg := newGroupMsg(ctx.Group.GroupID, ctx.Player.UserID, "C0C")
	ext.OnMessageReceived(ctx, msg)
	ctx.diceRandSrc = newPCGDiceSource(42)
	command := ext.CmdMap["coc"]
	run := func() int {
		msg.Message = ".coc 5"
		args := CommandParse(msg.Message, []string{"coc"}, []string{"."}, "QQ", false)
		result := command.Solve(ctx, msg, args)
		if !result.Solved || result.ShowHelp {
			t.Fatalf("command failed: %#v", result)
		}
		text, _ := VarGetValueStr(ctx, "$t制卡结果文本")
		stats := regexp.MustCompile(`(?:力量|敏捷|意志|体质|外貌|教育|体型|智力|幸运):(\d+)`).FindAllStringSubmatch(text, -1)
		if len(stats) != 45 {
			t.Fatalf("expected 5 cards / 45 attributes, got %d", len(stats))
		}
		high := 0
		for i := 0; i < 45; i += 9 {
			allHigh := true
			for _, stat := range stats[i : i+9] {
				value, _ := strconv.Atoi(stat[1])
				allHigh = allHigh && value >= 75
			}
			if allHigh {
				high++
			}
		}
		return high
	}
	if got := run(); got != 1 {
		t.Fatalf("high cards in activated batch = %d, want 1", got)
	}
	if got := run(); got != 0 {
		t.Fatalf("high cards after consumption = %d, want 0 for fixed seed", got)
	}
}

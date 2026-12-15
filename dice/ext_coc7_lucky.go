package dice

import (
	"strings"
	"sync"
)

// One pending card per sender, scoped to this dice instance. Repeating the
// phrase does not stack uses; a restart discards pending uses.
type cocLuckyCards struct{ pending sync.Map }

func (cards *cocLuckyCards) observe(_ *MsgContext, msg *Message) {
	if strings.TrimSpace(msg.Message) == "C0C" && msg.Sender.UserID != "" && !msg.Sender.IsRobot {
		cards.pending.Store(msg.Sender.UserID, struct{}{})
	}
}

func (cards *cocLuckyCards) take(userID string, count int64, roll func(int64) int64) int64 {
	if count <= 0 {
		return -1
	}
	if _, armed := cards.pending.LoadAndDelete(userID); !armed {
		return -1
	}
	return roll(count) - 1
}

func cocLuckyExpression(normal string, roll func(int64) int64) string {
	// 20% all 90; otherwise roll each attribute independently in 75..90.
	attribute := "(1d4+14)*5"
	if roll(5) == 1 {
		attribute = "90"
	}
	return strings.NewReplacer("3d6*5", attribute, "(2d6+6)*5", attribute).Replace(normal)
}

const cocCardExpression = `力量:{力量=3d6*5} 敏捷:{敏捷=3d6*5} 意志:{意志=3d6*5}\n体质:{体质=3d6*5} 外貌:{外貌=3d6*5} 教育:{教育=(2d6+6)*5}\n体型:{体型=(2d6+6)*5} 智力:{智力=(2d6+6)*5} 幸运:{幸运=3d6*5}\nHP:{(体质+体型)/10} <DB:{(力量 + 体型) < 65 ? -2, (力量 + 体型) < 85 ? -1, (力量 + 体型) < 125 ? 0, (力量 + 体型) < 165 ? '1d4', (力量 + 体型) < 205 ? '1d6'}> [{力量+敏捷+意志+体质+外貌+教育+体型+智力}/{力量+敏捷+意志+体质+外貌+教育+体型+智力+幸运}]`

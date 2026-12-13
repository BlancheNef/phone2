package trajectory

import (
	"github.com/BlancheNef/phone2/src/observe"
)

const maxSequence = 24 // 每次停留最多保留末尾 24 组，连续同类操作合并

func (a *Activity) appendInteraction(x observe.Interaction) {
	seq := a.Sequence
	if n := len(seq); n > 0 && seq[n-1].Action == x.Action && seq[n-1].Target == x.Target {
		seq[n-1].Count += x.Count
		return
	}
	if len(seq) == maxSequence {
		seq = seq[1:]
	}
	a.Sequence = append(seq, x)
}

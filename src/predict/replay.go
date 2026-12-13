package predict

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"

	"github.com/BlancheNef/phone2/src/behavior"
)

// Replay a v2 request with the same local retrieval as watch. No resource action is executed.
func Replay(ctx context.Context, path string, out io.Writer) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	const limit = 128 * 1024
	body, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return err
	}
	var p Request
	if len(body) > limit || json.Unmarshal(body, &p) != nil || p.Version != 2 || len(p.Trajectory) == 0 {
		return fmt.Errorf("需要一份 v2 预测请求")
	}
	p.BehaviorRules, err = behavior.MatchingRules(os.Getenv("PHONE2_BEHAVIOR_DIR"), p.Snapshot)
	if err != nil {
		return err
	}
	body, err = p.Encode()
	if err != nil {
		return err
	}
	endpoint := os.Getenv("PHONE2_PREDICT_URL")
	if endpoint == "" {
		_, err = fmt.Fprintln(out, string(body))
		return err
	}
	reply, err := NewSender(endpoint).Post(ctx, body)
	if err != nil {
		return err
	}
	var decision resourceDecision
	if err := json.Unmarshal(reply, &decision); err != nil {
		return err
	}
	if decision.Action == "kill" {
		permitted := allowedKills(p.Current.Bundle, p.Recent, p.Installed, p.Memory, p.KillCandidates)
		if err := validateKill(reply, decision.Target, permitted); err != nil {
			return err
		}
	}
	_, err = fmt.Fprintln(out, string(reply))
	return err
}

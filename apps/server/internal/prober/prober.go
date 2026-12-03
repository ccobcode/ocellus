// Package prober 经 dialer.Chain 执行只读资源探针 (SSH, 数据库, 云与 AI 密钥), 中心与节点共用.
package prober

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/ccobcode/ocellus/internal/dialer"
	"github.com/ccobcode/ocellus/internal/nodeapi"
	"github.com/ccobcode/ocellus/internal/rule"
)

// ZeroResources 任务结束后清零内存中的资源与跳板凭据.
func ZeroResources(t *nodeapi.ProbeTask) {
	if t == nil {
		return
	}
	t.Resource.Password = ""
	t.Resource.Extra = nil
	ZeroHops(t.Hops)
}

// ZeroHops 建链或任务结束后清零跳板凭据.
func ZeroHops(hops []nodeapi.Hop) {
	for i := range hops {
		hops[i].ProxyURL = ""
		for j := range hops[i].Candidates {
			hops[i].Candidates[j].Password = ""
			hops[i].Candidates[j].Extra = nil
		}
	}
}

func toSSHCandidate(c nodeapi.ProbeResource) dialer.SSHCandidate {
	return dialer.SSHCandidate{
		ID:       c.ID,
		Address:  c.Address,
		Username: c.Username,
		Password: c.Password,
		Extra:    c.Extra,
	}
}

const defaultMaxKeys = 10000

func budgetOf(task nodeapi.ProbeTask) int {
	if task.Budget.MaxKeys > 0 {
		return task.Budget.MaxKeys
	}
	return defaultMaxKeys
}

func OpenChain(ctx context.Context, hops []nodeapi.Hop, opts dialer.OpenOptions) (*dialer.Chain, error) {
	dhops := make([]dialer.Hop, 0, len(hops))
	for _, h := range hops {
		kind := strings.ToLower(strings.TrimSpace(h.Kind))
		if kind == "" {
			if strings.TrimSpace(h.ProxyURL) != "" && len(h.Candidates) == 0 {
				kind = dialer.HopProxy
			} else {
				kind = dialer.HopSSH
			}
		}
		dh := dialer.Hop{
			Kind:     kind,
			Label:    h.Host,
			Address:  h.Address,
			ProxyURL: h.ProxyURL,
		}
		if len(h.Candidates) > 0 {
			dh.Candidates = make([]dialer.SSHCandidate, len(h.Candidates))
			for i, c := range h.Candidates {
				dh.Candidates[i] = toSSHCandidate(c)
			}
		}
		dhops = append(dhops, dh)
	}
	return dialer.OpenChain(ctx, dhops, opts)
}

// Run 执行单个资源探针: 明确鉴权拒绝转为 ProbeResult{Valid: false}, 非 nil 错误表示传输或不支持的类型.
func Run(ctx context.Context, chain *dialer.Chain, task nodeapi.ProbeTask, ps *rule.ProbeSet) (nodeapi.ProbeResult, error) {
	if ps == nil {
		ps = rule.CompileProbeSet(nil)
	}
	var (
		res nodeapi.ProbeResult
		err error
	)
	switch task.Resource.Kind {
	case "ssh":
		res, err = probeSSH(ctx, chain, task, ps)
	case "mysql":
		res, err = probeMySQL(ctx, chain, task, ps)
	case "postgresql":
		res, err = probePostgreSQL(ctx, chain, task, ps)
	case "redis":
		res, err = probeRedis(ctx, chain, task, ps)
	case "mongodb":
		res, err = probeMongoDB(ctx, chain, task, ps)
	case "aws":
		res, err = probeAWS(ctx, chain, task, ps)
	case "alibaba-cloud":
		res, err = probeAlibabaCloud(ctx, chain, task, ps)
	case "tencent-cloud":
		res, err = probeTencentCloud(ctx, chain, task, ps)
	case "s3":
		res, err = probeS3(ctx, chain, task, ps)
	case "openai":
		res, err = probeOpenAI(ctx, chain, task, ps)
	case "anthropic":
		res, err = probeAnthropic(ctx, chain, task, ps)
	default:
		return nodeapi.ProbeResult{}, fmt.Errorf("unsupported resource kind %q", task.Resource.Kind)
	}
	var authErr dialer.AuthRejectedError
	if err != nil && errors.As(err, &authErr) {
		return nodeapi.ProbeResult{
			Valid:        false,
			InvalidError: authErr.Reason,
			Summary:      "authentication rejected: " + authErr.Reason,
		}, nil
	}
	return res, err
}

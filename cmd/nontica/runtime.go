package main

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"
)

type runtimeModelView struct {
	ID             string   `json:"id"`
	Name           string   `json:"name"`
	Provider       string   `json:"provider"`
	API            string   `json:"api"`
	Reasoning      bool     `json:"reasoning"`
	ContextWindow  int64    `json:"context_window"`
	MaxTokens      int64    `json:"max_tokens"`
	Input          []string `json:"input,omitempty"`
	Default        bool     `json:"default"`
	ThinkingLevels []string `json:"thinking_levels"`
}

type runtimeView struct {
	ID         string  `json:"id"`
	DaemonID   string  `json:"daemon_id"`
	Provider   string  `json:"provider"`
	DeviceName *string `json:"device_name"`
	CliVersion *string `json:"cli_version"`
	// DaemonVersion 是 nontica daemon 构建版本（12-09）；cli_version 是 pi 版本。
	DaemonVersion      *string            `json:"daemon_version"`
	Status             string             `json:"status"`
	LastSeenAt         *string            `json:"last_seen_at"`
	MaxConcurrentTasks int32              `json:"max_concurrent_tasks"`
	Models             []runtimeModelView `json:"models"`
	BlockedReason      string             `json:"blocked_reason,omitempty"`
}

func newRuntimeCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "runtime",
		Short: "Inspect daemon runtimes",
	}
	cmd.AddCommand(&cobra.Command{
		Use:   "list",
		Short: "List registered runtimes",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			client := newAPIClient(cmd)
			ws, err := resolveWorkspaceRef(cmd.Context(), client, workspaceRefFromCmd(cmd))
			if err != nil {
				return err
			}
			var out struct {
				Runtimes []runtimeView `json:"runtimes"`
			}
			if err := client.get(cmd.Context(), wsBase(ws.ID)+"/runtimes", &out); err != nil {
				return err
			}
			if len(out.Runtimes) == 0 {
				fmt.Println("no runtimes")
				return nil
			}
			fmt.Printf("%-36s %-12s %-16s %-8s %-8s %-10s %-10s %s\n",
				"ID", "PROVIDER", "DEVICE", "STATUS", "MAX", "DAEMON", "VERSION", "LAST SEEN")
			for _, runtime := range out.Runtimes {
				fmt.Printf("%-36s %-12s %-16s %-8s %-8d %-10s %-10s %s\n",
					runtime.ID, runtime.Provider, valueOr(runtime.DeviceName, "-"), runtime.Status,
					runtime.MaxConcurrentTasks, valueOr(runtime.DaemonVersion, "-"),
					valueOr(runtime.CliVersion, "-"),
					valueOr(runtime.LastSeenAt, "-"))
				fmt.Printf("  permissions: %s\n", runtimePolicyDetail(runtime.Provider))
				if runtime.BlockedReason != "" {
					fmt.Printf("  blocked_reason: %s\n", formatBlockedReason(runtime.BlockedReason))
				}
				if len(runtime.Models) == 0 {
					fmt.Println("  models: 未上报可用模型")
					continue
				}
				fmt.Println("  models:")
				for _, model := range runtime.Models {
					fmt.Printf("    - %s\n", formatRuntimeModel(runtime.Provider, model))
				}
			}
			return nil
		},
	})
	return cmd
}

func displayProvider(provider string) string {
	provider = strings.TrimSpace(provider)
	if provider == "" {
		return "-"
	}
	return provider
}

// runtimePolicyDetail states the server-enforced execution policy for the
// engine. Only api and cli Codex runs use YOLO; idle auto-runs use a
// workspace-write sandbox without extra network access.
func runtimePolicyDetail(provider string) string {
	switch strings.TrimSpace(provider) {
	case "codex":
		return "人工发起的 Codex 任务使用 YOLO（关闭沙箱与审批，拥有执行机当前用户的文件与网络访问权限）；闲时自动任务仅工作区可写、无额外网络、不等待人工"
	case "pi":
		return "Pi 运行时现有权限与自动任务策略"
	case "":
		return "-"
	default:
		return provider + " 运行时权限策略"
	}
}

func taskPolicyShort(provider, source string) string {
	switch strings.TrimSpace(provider) {
	case "codex":
		switch strings.TrimSpace(source) {
		case "api", "cli":
			return "YOLO"
		case "auto":
			return "工作区可写"
		default:
			return "未知来源"
		}
	case "pi":
		return "Pi"
	case "":
		return "-"
	default:
		return provider
	}
}

func taskPolicyDetail(provider, source string) string {
	switch strings.TrimSpace(provider) {
	case "codex":
		switch strings.TrimSpace(source) {
		case "api", "cli":
			return "人工 Codex 运行：YOLO（danger-full-access，关闭沙箱与审批，拥有执行机当前用户的文件与网络访问权限）"
		case "auto":
			return "Codex 闲时自动运行：工作区可写沙箱，无额外网络，不等待人工"
		default:
			return "Codex 任务来源未知（" + valueOr(&source, "-") + "），权限策略待确认，不按人工 YOLO 执行"
		}
	case "pi":
		return "Pi 运行时现有权限策略"
	case "":
		return "-"
	default:
		return provider + " 运行时权限策略"
	}
}

var blockedReasonDescriptions = map[string]string{
	"session_unrecoverable":      "历史会话不可恢复；确认没有活跃任务后可显式重开，旧消息会保留",
	"bound_runtime_offline":      "会话绑定的执行机离线，任务保持排队等待该机器",
	"original_runtime_offline":   "原执行机离线，任务留在队列等待原机上线",
	"runtime_provider_mismatch":  "绑定执行机的引擎与会话记录不一致",
	"model_unavailable":          "会话使用的模型当前不可用",
	"credentials_required":       "服务端需要分离且非空的人工与 daemon 凭据",
	"runtime_offline":            "执行机离线",
	"models_unavailable":         "执行机没有可用模型目录",
	"thinking_level_unavailable": "当前模型不支持所选推理强度",
}

func formatBlockedReason(reason string) string {
	reason = strings.TrimSpace(reason)
	if reason == "" {
		return "-"
	}
	if description, ok := blockedReasonDescriptions[reason]; ok {
		return reason + " — " + description
	}
	return reason
}

func formatRuntimeModel(engine string, model runtimeModelView) string {
	selector := strings.TrimSpace(model.ID)
	if engine == "pi" && strings.TrimSpace(model.Provider) != "" {
		selector = strings.TrimSpace(model.Provider) + "/" + selector
	}
	if selector == "" {
		selector = "-"
	}
	parts := make([]string, 0, 5)
	if model.Default {
		parts = append(parts, "default")
	}
	if model.Name != "" && model.Name != model.ID {
		parts = append(parts, "name="+model.Name)
	}
	if engine == "codex" && model.Provider != "" {
		parts = append(parts, "vendor="+model.Provider)
	}
	if model.Reasoning {
		parts = append(parts, "reasoning")
	}
	if len(model.Input) > 0 {
		parts = append(parts, "input="+strings.Join(model.Input, ","))
	}
	switch {
	case model.ThinkingLevels != nil && len(model.ThinkingLevels) == 0:
		parts = append(parts, "thinking_levels=[]（只可留空）")
	case len(model.ThinkingLevels) > 0:
		parts = append(parts, "thinking_levels="+strings.Join(model.ThinkingLevels, ","))
	case engine == "codex":
		parts = append(parts, "thinking_levels=未上报（旧服务端）")
	}
	if len(parts) == 0 {
		return selector
	}
	return selector + "  " + strings.Join(parts, "  ")
}

func taskRuntimeColumn(task taskView) string {
	if task.RuntimeID != nil && *task.RuntimeID != "" {
		return shortID(task.RuntimeID)
	}
	if task.TargetRuntimeID != nil && *task.TargetRuntimeID != "" {
		if task.Status == "queued" {
			return "wait:" + shortID(task.TargetRuntimeID)
		}
		return "target:" + shortID(task.TargetRuntimeID)
	}
	if task.Status == "queued" {
		return "any"
	}
	return "-"
}

func taskWaitingDetail(task taskView) string {
	if task.CancelRequestedAt != nil && *task.CancelRequestedAt != "" &&
		(task.Status == "queued" || task.Status == "dispatched" || task.Status == "running") {
		return "已请求取消，等待执行机确认"
	}
	switch task.Status {
	case "queued":
		if task.TargetRuntimeID != nil && *task.TargetRuntimeID != "" {
			// target_runtime_id may be an agent binding that has never run a
			// task, so tasks cannot safely label it as the original runtime.
			return "等待指定执行机 " + *task.TargetRuntimeID + "（离线或繁忙时继续排队）"
		}
		if task.Provider != "" {
			return "等待任一在线 " + task.Provider + " 执行机"
		}
		return "等待在线执行机"
	case "dispatched":
		return "已领取，等待执行机开始运行"
	default:
		return ""
	}
}

package server

import (
	"context"
	"fmt"
	"github.com/9904099/teldeck/internal/queue"
	"strings"
)

type batchOutcome struct {
	ID        string `json:"id"`
	Error     string `json:"error,omitempty"`
	Unchanged bool   `json:"unchanged,omitempty"`
}
type batchResult struct {
	Updated   int            `json:"updated"`
	Failed    int            `json:"failed"`
	Unchanged int            `json:"unchanged"`
	Results   []batchOutcome `json:"results"`
}

func batchDownloadControl(ctx context.Context, deps Dependencies, ids []string, action string) batchResult {
	result := batchResult{Results: []batchOutcome{}}
	seen := map[string]bool{}
	for _, id := range ids {
		if seen[id] {
			continue
		}
		seen[id] = true
		item := batchOutcome{ID: id}
		task, err := deps.Queue.Get(ctx, id)
		if err == nil {
			switch action {
			case "pause":
				switch task.Status {
				case queue.StatusRunning, queue.StatusQueued, queue.StatusRetryWait, queue.StatusNetworkWait:
					err = deps.Scheduler.Pause(ctx, id)
				case queue.StatusPaused:
					item.Unchanged = true
				default:
					err = fmt.Errorf("当前状态不能暂停")
				}
			case "start":
				switch task.Status {
				case queue.StatusPaused, queue.StatusRetryWait:
					err = deps.Scheduler.Resume(ctx, id)
				case queue.StatusFailed, queue.StatusCanceled:
					err = deps.Scheduler.Retry(ctx, id)
				case queue.StatusQueued, queue.StatusRunning, queue.StatusNetworkWait, queue.StatusCompleted:
					item.Unchanged = true
				case queue.StatusBlockedSourceChanged:
					reason := "源或本地文件校验冲突"
					switch {
					case strings.Contains(task.LastError, "existing target size differs from expected source"):
						reason = "目标文件大小与预期源不一致"
					case strings.Contains(task.LastError, "existing target is not owned by a fully downloaded task"):
						reason = "目标文件归属无法确认（当前任务未完整下载）"
					case strings.Contains(task.LastError, "part file is larger than expected source"):
						reason = "临时文件大小超过预期源"
					case task.LastError == "" || task.LastError == "source_unavailable":
						reason = "历史原因未保留"
					}
					err = fmt.Errorf("%s；需检查源信息、同路径任务及文件归属，未自动重试或改动文件", reason)
				default:
					err = fmt.Errorf("当前状态不能开始，请检查任务")
				}
			}
		}
		if err != nil {
			item.Error = "任务操作失败：" + err.Error()
			result.Failed++
		} else if item.Unchanged {
			result.Unchanged++
		} else {
			result.Updated++
		}
		result.Results = append(result.Results, item)
	}
	return result
}

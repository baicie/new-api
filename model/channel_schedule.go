package model

import (
	"fmt"
	"strings"
	"time"
)

// 渠道时间窗：把「只在这些时段参与选路」表达在渠道自己身上。
//
// 存在的原因：上游按峰谷分时计价（如 DeepSeek 工作日 09:00-12:00、14:00-18:00
// 为高峰，单价是闲时的两倍），希望高峰段先走自有渠道、把付费渠道留到闲时。
// 以前只能靠外部定时任务改 channels.status，问题是：改库对选路是「整条渠道
// 消失」，管理端看到的也是「已禁用」，无法区分「人为停用」与「时段未到」，
// 而且部署到新机器时要另配 cron。
//
// 这里只影响**选路**，不改 status：面板上渠道仍显示启用，到点自动恢复，
// 无需任何外部调度。

// channelScheduleLayout 时间窗文本格式：逗号分隔的 "HH:MM-HH:MM"，
// 支持跨零点（"19:00-09:00" 表示 19:00 到次日 09:00）。
const channelScheduleLayout = "15:04"

// parseChannelSchedule 把 "09:00-12:00,14:00-18:00" 解析成区间列表。
// 空串 = 不限制（返回 nil, nil），由调用方按「全时段可用」处理。
func parseChannelSchedule(raw string) ([][2]int, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}
	var windows [][2]int
	for segment := range strings.SplitSeq(raw, ",") {
		segment = strings.TrimSpace(segment)
		if segment == "" {
			continue
		}
		left, right, found := strings.Cut(segment, "-")
		if !found {
			return nil, fmt.Errorf("时间窗 %q 缺少 - 分隔", segment)
		}
		start, err := parseClock(strings.TrimSpace(left))
		if err != nil {
			return nil, err
		}
		end, err := parseClock(strings.TrimSpace(right))
		if err != nil {
			return nil, err
		}
		if start == end {
			return nil, fmt.Errorf("时间窗 %q 起止相同", segment)
		}
		windows = append(windows, [2]int{start, end})
	}
	return windows, nil
}

// parseClock 把 "HH:MM" 解析成当天分钟数。
func parseClock(value string) (int, error) {
	parsed, err := time.Parse(channelScheduleLayout, value)
	if err != nil {
		return 0, fmt.Errorf("时间 %q 不是 HH:MM 格式", value)
	}
	return parsed.Hour()*60 + parsed.Minute(), nil
}

// withinWindows 判断 minute（当天分钟数）是否落在任一区间内。
// 起止相等的情况已在解析期拒绝，所以这里只需处理 start < end 与跨零点两种。
func withinWindows(minute int, windows [][2]int) bool {
	for _, window := range windows {
		start, end := window[0], window[1]
		if start < end {
			if minute >= start && minute < end {
				return true
			}
			continue
		}
		// 跨零点：19:00-09:00 命中 [19:00, 24:00) 与 [00:00, 09:00)
		if minute >= start || minute < end {
			return true
		}
	}
	return false
}

// scheduleAllows 报告渠道在 now 时刻是否允许参与选路。
// 未配置时间窗（或配置非法）一律放行：配置写错不该让渠道整体不可用。
func (channel *Channel) scheduleAllows(now time.Time) bool {
	windows, err := parseChannelSchedule(channel.GetScheduleWindows())
	if err != nil || len(windows) == 0 {
		return true
	}
	return withinWindows(now.Hour()*60+now.Minute(), windows)
}

// ChannelScheduleAllows 供选路侧调用，nil 渠道视为放行。
func ChannelScheduleAllows(channel *Channel, now time.Time) bool {
	if channel == nil {
		return true
	}
	return channel.scheduleAllows(now)
}

// ValidateChannelSchedule 供管理端保存前校验，避免把错格式写进库。
func ValidateChannelSchedule(raw string) error {
	_, err := parseChannelSchedule(raw)
	return err
}

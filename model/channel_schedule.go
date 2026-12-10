package model

import (
	"fmt"
	"strconv"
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
//
// 文本格式：逗号分隔的若干段，每段 `[星期:]HH:MM-HH:MM`
//
//	09:00-12:00                     每天 09:00-12:00
//	1-5:09:00-12:00                 周一到周五 09:00-12:00（1=周一 … 7=周日）
//	1-5:18:00-24:00,6-7:00:00-24:00 工作日晚上 + 周末全天
//	19:00-09:00                     跨零点：19:00 到次日 09:00
//
// 星期段是可选的；省略即每天生效。END 允许 24:00 表示当天结束，这样「整段
// 整天」不必写成 23:59 而丢掉最后一分钟。

// channelScheduleLayout 时间部分格式。
const channelScheduleLayout = "15:04"

// scheduleWindow 一个时间窗。days 为空表示每天生效。
type scheduleWindow struct {
	days  []int // ISO 星期，1=周一 … 7=周日
	start int   // 当天分钟数，0-1440
	end   int   // 当天分钟数，0-1440（1440 表示当天结束）
}

// parseChannelSchedule 解析时间窗文本。空串 = 不限制（返回 nil, nil）。
func parseChannelSchedule(raw string) ([]scheduleWindow, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}
	var windows []scheduleWindow
	for segment := range strings.SplitSeq(raw, ",") {
		segment = strings.TrimSpace(segment)
		if segment == "" {
			continue
		}
		window, err := parseScheduleSegment(segment)
		if err != nil {
			return nil, err
		}
		windows = append(windows, window)
	}
	return windows, nil
}

// parseScheduleSegment 解析单段 `[星期:]HH:MM-HH:MM`。
func parseScheduleSegment(segment string) (scheduleWindow, error) {
	var window scheduleWindow
	timePart := segment
	// 星期前缀与时间都含数字，只能靠「前缀能否解析成 1-7 的星期」区分：
	// "1-5:09:00-12:00" 的前缀 1-5 合法，而 "14:00-18:00" 的前缀 14 越界，
	// 必须回退成时间本身，否则 14 点会被当成星期而报错。
	if left, right, found := strings.Cut(segment, ":"); found && isDaySpec(left) {
		if days, err := parseDaySpec(left); err == nil {
			window.days = days
			timePart = right
		}
	}
	left, right, found := strings.Cut(timePart, "-")
	if !found {
		return window, fmt.Errorf("时间窗 %q 缺少 - 分隔", segment)
	}
	start, err := parseClock(strings.TrimSpace(left))
	if err != nil {
		return window, err
	}
	end, err := parseClock(strings.TrimSpace(right))
	if err != nil {
		return window, err
	}
	if start == end {
		return window, fmt.Errorf("时间窗 %q 起止相同", segment)
	}
	window.start, window.end = start, end
	return window, nil
}

// isDaySpec 判断前缀形状是否可能是星期规格（纯数字与连字符）。
// 只做形状判断，范围校验由 parseDaySpec 负责——调用方在解析失败时会回退成
// 时间部分（"14:00-18:00" 的前缀 14 越界，属于时间而非星期）。
func isDaySpec(value string) bool {
	if value == "" {
		return false
	}
	for _, r := range value {
		if (r < '0' || r > '9') && r != '-' {
			return false
		}
	}
	return true
}

// parseDaySpec 解析 "1-5" / "6" 这类星期规格。
func parseDaySpec(value string) ([]int, error) {
	left, right, found := strings.Cut(value, "-")
	if !found {
		day, err := parseDay(left)
		if err != nil {
			return nil, err
		}
		return []int{day}, nil
	}
	from, err := parseDay(left)
	if err != nil {
		return nil, err
	}
	to, err := parseDay(right)
	if err != nil {
		return nil, err
	}
	if from > to {
		return nil, fmt.Errorf("星期范围 %q 起大于止", value)
	}
	days := make([]int, 0, to-from+1)
	for day := from; day <= to; day++ {
		days = append(days, day)
	}
	return days, nil
}

// parseDay 解析单个 ISO 星期数字（1=周一 … 7=周日）。
func parseDay(value string) (int, error) {
	day, err := strconv.Atoi(strings.TrimSpace(value))
	if err != nil || day < 1 || day > 7 {
		return 0, fmt.Errorf("星期 %q 不是 1-7", value)
	}
	return day, nil
}

// parseClock 把 "HH:MM" 解析成当天分钟数，额外接受 "24:00" 表示当天结束。
func parseClock(value string) (int, error) {
	if value == "24:00" {
		return 24 * 60, nil
	}
	parsed, err := time.Parse(channelScheduleLayout, value)
	if err != nil {
		return 0, fmt.Errorf("时间 %q 不是 HH:MM 格式", value)
	}
	return parsed.Hour()*60 + parsed.Minute(), nil
}

// containsDay 报告星期规格是否覆盖 day（ISO 1-7）。空规格表示每天。
func containsDay(days []int, day int) bool {
	if len(days) == 0 {
		return true
	}
	for _, item := range days {
		if item == day {
			return true
		}
	}
	return false
}

// withinWindows 判断 now 是否落在任一时间窗内。
//
// 跨零点窗口（start > end）分两段命中：今天 start 之后，或昨天 start 之后
// 延续到今天 end 之前。后者必须回看昨天是否也在该窗口的星期规格内，
// 否则「工作日 18:00-24:00」这类写法会在周一凌晨误判。
func withinWindows(now time.Time, windows []scheduleWindow) bool {
	minute := now.Hour()*60 + now.Minute()
	isoToday := effectiveWeekday(now)
	isoYesterday := effectiveWeekday(now.AddDate(0, 0, -1))
	for _, window := range windows {
		if window.start < window.end {
			if containsDay(window.days, isoToday) && minute >= window.start && minute < window.end {
				return true
			}
			continue
		}
		if containsDay(window.days, isoToday) && minute >= window.start {
			return true
		}
		if containsDay(window.days, isoYesterday) && minute < window.end {
			return true
		}
	}
	return false
}

// effectiveWeekday 返回 now 在「工作日常规」下的 ISO 星期（1=周一 … 7=周日）。
//
// 与 isoWeekday 的区别是它把法定节假日与调休上班算进去：
//   - 放假日一律返回 7（按周末处理），这样「工作日」窗口在假期自动不生效；
//   - 调休上班日一律返回 1（按工作日处理），周末补班那天窗口照常生效。
//
// 节假日快照未加载（拉取失败或首次启动尚未完成）时退回纯星期判断，
// 这是有意的降级：宁可少认几个节假日，也不要让时间窗整体失效。
func effectiveWeekday(now time.Time) int {
	date := now.Format("2006-01-02")
	holidayLock.RLock()
	_, isOffDay := holidayOffDays[date]
	_, isWorkday := holidayWorkdays[date]
	holidayLock.RUnlock()
	switch {
	case isWorkday:
		return 1
	case isOffDay:
		return 7
	}
	return isoWeekday(now)
}

// isoWeekday 返回 ISO 星期（1=周一 … 7=周日），与 time.Weekday 的周日=0 对齐换算。
func isoWeekday(now time.Time) int {
	weekday := int(now.Weekday())
	if weekday == 0 {
		return 7
	}
	return weekday
}

// scheduleAllows 报告渠道在 now 时刻是否允许参与选路。
// 未配置时间窗（或配置非法）一律放行：配置写错不该让渠道整体不可用。
func (channel *Channel) scheduleAllows(now time.Time) bool {
	windows, err := parseChannelSchedule(channel.GetScheduleWindows())
	if err != nil || len(windows) == 0 {
		return true
	}
	return withinWindows(now, windows)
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

// SchedulePresetDeepSeekOffPeak 是 DeepSeek 官方峰谷口径下的「闲时」表达式。
//
// 官方规则（api-docs.deepseek.com/zh-cn/quick_start/pricing/）：
// 高峰 = 北京时间周一至周五（不含法定节假日）09:00-12:00、14:00-18:00；
// 其余时段含周末与法定节假日全天均为空闲时段，闲时单价是高峰的一半。
//
// 表达式取高峰的补集：工作日 18:00-24:00 与 00:00-09:00、12:00-14:00，
// 再加周末全天。节假日无法用星期/时间表达（需要日历表），这一段由面板提示
// 用户自行判断，不在表达式里硬编码。
const SchedulePresetDeepSeekOffPeak = "1-5:00:00-09:00,1-5:12:00-14:00,1-5:18:00-24:00,6-7:00:00-24:00"

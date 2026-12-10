package model

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestParseChannelSchedule 时间窗文本的解析与拒绝规则。
func TestParseChannelSchedule(t *testing.T) {
	cases := []struct {
		name    string
		raw     string
		want    []scheduleWindow
		wantErr bool
	}{
		{name: "空串表示不限制", raw: "", want: nil},
		{name: "单段每天", raw: "09:00-12:00", want: []scheduleWindow{{nil, 540, 720}}},
		{name: "多段", raw: "09:00-12:00,14:00-18:00", want: []scheduleWindow{{nil, 540, 720}, {nil, 840, 1080}}},
		{name: "容忍空格", raw: " 09:00 - 12:00 , 14:00-18:00 ", want: []scheduleWindow{{nil, 540, 720}, {nil, 840, 1080}}},
		{name: "跨零点", raw: "19:00-09:00", want: []scheduleWindow{{nil, 1140, 540}}},
		{name: "单星期", raw: "6:00:00-24:00", want: []scheduleWindow{{[]int{6}, 0, 1440}}},
		{name: "星期范围", raw: "1-5:09:00-12:00", want: []scheduleWindow{{[]int{1, 2, 3, 4, 5}, 540, 720}}},
		{name: "24:00 表示当天结束", raw: "1-5:18:00-24:00", want: []scheduleWindow{{[]int{1, 2, 3, 4, 5}, 1080, 1440}}},
		{name: "缺分隔符", raw: "09:00", wantErr: true},
		{name: "时间格式错", raw: "9-12", wantErr: true},
		{name: "起止相同", raw: "09:00-09:00", wantErr: true},
		{name: "星期越界", raw: "8:09:00-12:00", wantErr: true},
		{name: "星期起大于止", raw: "5-2:09:00-12:00", wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := parseChannelSchedule(tc.raw)
			if tc.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

// TestWithinWindows 边界包含规则：左闭右开。
func TestWithinWindows(t *testing.T) {
	windows, err := parseChannelSchedule("09:00-12:00,14:00-18:00")
	require.NoError(t, err)
	for _, tc := range []struct {
		clock string
		want  bool
	}{
		{"08:59", false},
		{"09:00", true}, // 左闭
		{"11:59", true},
		{"12:00", false}, // 右开
		{"13:59", false},
		{"14:00", true},
		{"17:59", true},
		{"18:00", false},
		{"23:00", false},
	} {
		assert.Equal(t, tc.want, withinWindows(atClock(t, "2026-12-10", tc.clock), windows), tc.clock)
	}
}

// TestWithinWindowsCrossMidnight 跨零点窗口覆盖前一天晚上与次日凌晨。
func TestWithinWindowsCrossMidnight(t *testing.T) {
	windows, err := parseChannelSchedule("19:00-09:00")
	require.NoError(t, err)
	for _, tc := range []struct {
		clock string
		want  bool
	}{
		{"18:59", false},
		{"19:00", true},
		{"23:59", true},
		{"00:00", true},
		{"08:59", true},
		{"09:00", false},
		{"12:00", false},
	} {
		assert.Equal(t, tc.want, withinWindows(atClock(t, "2026-12-10", tc.clock), windows), tc.clock)
	}
}

// TestWithinWindowsWeekday 星期规格只在该星期生效；周末用 6-7 表达。
func TestWithinWindowsWeekday(t *testing.T) {
	// 2026-12-10 是周四(4)，12-12 是周六(6)，12-13 是周日(7)。
	workday, err := parseChannelSchedule("1-5:09:00-12:00")
	require.NoError(t, err)
	assert.True(t, withinWindows(atClock(t, "2026-12-10", "10:00"), workday), "周四应命中")
	assert.False(t, withinWindows(atClock(t, "2026-12-12", "10:00"), workday), "周六不应命中")
	assert.False(t, withinWindows(atClock(t, "2026-12-13", "10:00"), workday), "周日不应命中")

	weekend, err := parseChannelSchedule("6-7:00:00-24:00")
	require.NoError(t, err)
	assert.True(t, withinWindows(atClock(t, "2026-12-12", "00:00"), weekend), "周六零点应命中")
	assert.True(t, withinWindows(atClock(t, "2026-12-13", "23:59"), weekend), "周日深夜应命中")
	assert.False(t, withinWindows(atClock(t, "2026-12-10", "10:00"), weekend), "周四不应命中")
}

// TestWithinWindowsWeekdayCrossMidnight 带星期的跨零点窗口要看**昨天**是否也在规格内。
func TestWithinWindowsWeekdayCrossMidnight(t *testing.T) {
	// 工作日 18:00 到次日 09:00：周五晚延续到周六早上应当命中，
	// 周日凌晨（周六晚延续）不应当命中——因为周六不在 1-5 内。
	windows, err := parseChannelSchedule("1-5:18:00-09:00")
	require.NoError(t, err)
	assert.True(t, withinWindows(atClock(t, "2026-12-10", "20:00"), windows), "周四晚应命中")
	assert.True(t, withinWindows(atClock(t, "2026-12-11", "08:00"), windows), "周五凌晨（周四晚延续）应命中")
	assert.True(t, withinWindows(atClock(t, "2026-12-12", "08:00"), windows), "周六凌晨（周五晚延续）应命中")
	assert.False(t, withinWindows(atClock(t, "2026-12-13", "08:00"), windows), "周日凌晨（周六晚延续）不应命中")
}

// TestChannelScheduleAllows 未配置与非法配置都放行。
func TestChannelScheduleAllows(t *testing.T) {
	now := atClock(t, "2026-12-10", "10:00") // 周四 10:00

	var unset Channel
	assert.True(t, ChannelScheduleAllows(&unset, now), "未配置时间窗应放行")

	invalid := "09:00"
	broken := Channel{ScheduleWindows: &invalid}
	assert.True(t, ChannelScheduleAllows(&broken, now), "非法配置应放行而不是拦死")

	inside := "09:00-12:00"
	open := Channel{ScheduleWindows: &inside}
	assert.True(t, ChannelScheduleAllows(&open, now))

	outside := "14:00-18:00"
	closed := Channel{ScheduleWindows: &outside}
	assert.False(t, ChannelScheduleAllows(&closed, now))

	assert.True(t, ChannelScheduleAllows(nil, now), "nil 渠道应放行")
}

// atClock 按本地时区构造时间点。
func atClock(t *testing.T, date, clock string) time.Time {
	t.Helper()
	parsed, err := time.ParseInLocation("2006-01-02 15:04", date+" "+clock, time.Local)
	require.NoError(t, err)
	return parsed
}

// TestDeepSeekOffPeakPreset 预设表达式必须能解析，且覆盖官方口径的闲时边界。
func TestDeepSeekOffPeakPreset(t *testing.T) {
	windows, err := parseChannelSchedule(SchedulePresetDeepSeekOffPeak)
	require.NoError(t, err, "预设表达式必须可解析")

	cases := []struct {
		at   string
		want bool
		note string
	}{
		{"2026-12-10 08:59", true, "周四 早于9点=闲时"},
		{"2026-12-10 09:00", false, "周四 高峰起"},
		{"2026-12-10 11:59", false, "周四 高峰中"},
		{"2026-12-10 12:00", true, "周四 午间=闲时"},
		{"2026-12-10 13:59", true, "周四 午间末=闲时"},
		{"2026-12-10 14:00", false, "周四 下午高峰起"},
		{"2026-12-10 17:59", false, "周四 下午高峰中"},
		{"2026-12-10 18:00", true, "周四 傍晚=闲时"},
		{"2026-12-10 23:59", true, "周四 深夜=闲时"},
		{"2026-12-12 10:00", true, "周六全天=闲时"},
		{"2026-12-13 15:00", true, "周日全天=闲时"},
	}
	for _, tc := range cases {
		got := withinWindows(atClock(t, tc.at[:10], tc.at[11:]), windows)
		assert.Equal(t, tc.want, got, "%s %s", tc.at, tc.note)
	}
}

// TestEffectiveWeekdayWithHolidays 放假日按周日、调休上班日按周一处理。
func TestEffectiveWeekdayWithHolidays(t *testing.T) {
	defer SetHolidaySnapshotForTest(nil, nil)
	// 2026-10-01 是周四且为国庆；2026-10-10 是周六但调休上班。
	SetHolidaySnapshotForTest(
		map[string]string{"2026-10-01": "国庆节"},
		map[string]string{"2026-10-10": "国庆节"},
	)

	assert.Equal(t, 7, effectiveWeekday(atClock(t, "2026-10-01", "10:00")),
		"放假日应按周日处理")
	assert.Equal(t, 1, effectiveWeekday(atClock(t, "2026-10-10", "10:00")),
		"调休上班日应按周一处理")
	assert.Equal(t, 4, effectiveWeekday(atClock(t, "2026-10-08", "10:00")),
		"普通周四不受影响")
}

// TestScheduleRespectsHolidays 工作日窗口在节假日不生效、调休日生效。
func TestScheduleRespectsHolidays(t *testing.T) {
	defer SetHolidaySnapshotForTest(nil, nil)
	SetHolidaySnapshotForTest(
		map[string]string{"2026-10-01": "国庆节"},
		map[string]string{"2026-10-10": "国庆节"},
	)
	workdayOnly := "1-5:09:00-12:00"
	windows, err := parseChannelSchedule(workdayOnly)
	require.NoError(t, err)

	assert.False(t, withinWindows(atClock(t, "2026-10-01", "10:00"), windows),
		"国庆（周四）属节假日，工作日窗口不应命中")
	assert.True(t, withinWindows(atClock(t, "2026-10-10", "10:00"), windows),
		"调休上班日（周六）应按工作日命中")
	assert.True(t, withinWindows(atClock(t, "2026-10-08", "10:00"), windows),
		"普通周四照常命中")
}

// TestHolidaySnapshotIsolation 快照读写不共享底层 map，避免调用方改到缓存。
func TestHolidaySnapshotIsolation(t *testing.T) {
	defer SetHolidaySnapshotForTest(nil, nil)
	SetHolidaySnapshotForTest(map[string]string{"2026-01-01": "元旦"}, nil)

	offDays, _, _ := HolidaySnapshot()
	offDays["2026-01-02"] = "被外部写入"

	again, _, _ := HolidaySnapshot()
	assert.NotContains(t, again, "2026-01-02", "快照返回的副本不应影响缓存")
}

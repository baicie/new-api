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
		want    [][2]int
		wantErr bool
	}{
		{name: "空串表示不限制", raw: "", want: nil},
		{name: "单段", raw: "09:00-12:00", want: [][2]int{{540, 720}}},
		{name: "多段", raw: "09:00-12:00,14:00-18:00", want: [][2]int{{540, 720}, {840, 1080}}},
		{name: "容忍空格", raw: " 09:00 - 12:00 , 14:00-18:00 ", want: [][2]int{{540, 720}, {840, 1080}}},
		{name: "跨零点", raw: "19:00-09:00", want: [][2]int{{1140, 540}}},
		{name: "缺分隔符", raw: "09:00", wantErr: true},
		{name: "时间格式错", raw: "9-12", wantErr: true},
		{name: "起止相同", raw: "09:00-09:00", wantErr: true},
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

// TestWithinWindows 边界包含规则：左闭右开，跨零点两段都命中。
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
		assert.Equal(t, tc.want, withinWindows(clockToMinute(t, tc.clock), windows), tc.clock)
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
		assert.Equal(t, tc.want, withinWindows(clockToMinute(t, tc.clock), windows), tc.clock)
	}
}

// TestChannelScheduleAllows 未配置与非法配置都放行：配置写错不该让渠道整体不可用。
func TestChannelScheduleAllows(t *testing.T) {
	now := time.Date(2026, 12, 10, 10, 0, 0, 0, time.Local) // 周四 10:00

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

func clockToMinute(t *testing.T, clock string) int {
	t.Helper()
	minute, err := parseClock(clock)
	require.NoError(t, err)
	return minute
}

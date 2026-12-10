package model

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
)

// 中国法定节假日的只读缓存，供渠道时间窗判断「今天算不算工作日」。
//
// 为什么需要它：DeepSeek 的峰谷口径是「工作日高峰、其余含法定节假日全闲时」。
// 时间窗表达式只能表达星期与钟点，表达不了「哪天是节假日、哪天是调休上班」，
// 而这两件事每年由国务院公告调整、还会出现周末调休上班。
//
// 数据源是 GitHub 上的公开 JSON（NateScarlet/holiday-cn），每年一个文件，
// 每条形如 {"date":"2026-02-15","isOffDay":true,"name":"春节"}。
// isOffDay=false 的条目是**调休上班日**（周末但要上班），这类日期必须按
// 工作日处理，否则节假日调休那几天会误判成闲时。
//
// 刷新频率刻意放低（默认 7 天）：放假安排一年才变几次，且公告后数据源
// 也只是偶尔更新。拉取失败一律沿用上次成功的快照，绝不让缓存变空——
// 空缓存会让所有节假日判断退化成「只看星期」，反而比不判断更糟。

const (
	// HolidayRefreshInterval 刷新间隔，7 天。
	HolidayRefreshInterval = 7 * 24 * time.Hour
	// holidayFetchTimeout 单个源的单次拉取超时。
	holidayFetchTimeout = 15 * time.Second
	// holidayCoverYears 需要预取的年份数（今年与明年）。
	holidayCoverYears = 2
)

// holidayCNURLs 按优先级排列的数据源模板，%d 是四位年份。
//
// 直连 GitHub 在国内机器上极不稳定（实测三次里两次 TLS 握手超时），
// 所以把 CDN 镜像排前面：jsDelivr 走自己的 CDN，ghfast 是 GitHub 代理。
// 直连留作最后兜底——镜像都可能被墙或下线，直连至少还有机会。
var holidayCNURLs = []string{
	"https://cdn.jsdelivr.net/gh/NateScarlet/holiday-cn@master/%d.json",
	"https://ghfast.top/https://raw.githubusercontent.com/NateScarlet/holiday-cn/master/%d.json",
	"https://raw.githubusercontent.com/NateScarlet/holiday-cn/master/%d.json",
}

// holidayCNEntry 数据源里的一天。
type holidayCNEntry struct {
	Date     string `json:"date"`
	IsOffDay bool   `json:"isOffDay"`
	Name     string `json:"name"`
}

// holidayCNYear 数据源里的一年。
type holidayCNYear struct {
	Days []holidayCNEntry `json:"days"`
}

var (
	// holidayOffDays 放假日集合（YYYY-MM-DD）。
	holidayOffDays map[string]string
	// holidayWorkdays 调休上班日集合（YYYY-MM-DD）。优先于星期判断。
	holidayWorkdays map[string]string
	holidayLock     sync.RWMutex
	// holidayLoadedAt 上次成功拉取时间，零值表示从未成功。
	holidayLoadedAt time.Time
)

// RefreshHolidays 拉取今年与明年的放假安排，成功才替换快照。
func RefreshHolidays() error {
	year := time.Now().Year()
	offDays := make(map[string]string)
	workdays := make(map[string]string)
	var failures []string
	for offset := range holidayCoverYears {
		target := year + offset
		payload, err := fetchHolidayYear(target)
		if err != nil {
			failures = append(failures, fmt.Sprintf("%d: %v", target, err))
			continue
		}
		for _, day := range payload.Days {
			if strings.TrimSpace(day.Date) == "" {
				continue
			}
			if day.IsOffDay {
				offDays[day.Date] = day.Name
				continue
			}
			workdays[day.Date] = day.Name
		}
	}
	if len(offDays) == 0 {
		// 一个放假日都没拿到，说明这次拉取整体失败：保留旧快照。
		return fmt.Errorf("未取得任何节假日数据（%s）", strings.Join(failures, "; "))
	}
	holidayLock.Lock()
	holidayOffDays, holidayWorkdays = offDays, workdays
	holidayLoadedAt = time.Now()
	holidayLock.Unlock()
	if len(failures) > 0 {
		common.SysLog(common.LogText("holiday calendar partially refreshed") + ": " + strings.Join(failures, "; "))
	}
	return nil
}

// fetchHolidayYear 依次尝试各数据源，第一个成功的即返回。
func fetchHolidayYear(year int) (holidayCNYear, error) {
	var lastErr error
	for _, template := range holidayCNURLs {
		payload, err := fetchHolidayFrom(fmt.Sprintf(template, year))
		if err == nil {
			return payload, nil
		}
		lastErr = err
	}
	return holidayCNYear{}, lastErr
}

// fetchHolidayFrom 从单个地址取一年的数据。
func fetchHolidayFrom(url string) (holidayCNYear, error) {
	var payload holidayCNYear
	ctx, cancel := context.WithTimeout(context.Background(), holidayFetchTimeout)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return payload, err
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		return payload, err
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusOK {
		return payload, fmt.Errorf("HTTP %d", response.StatusCode)
	}
	// 数据源响应很小（几 KB），直接读全部再解析。
	body, err := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	if err != nil {
		return payload, err
	}
	if err := common.Unmarshal(body, &payload); err != nil {
		return payload, err
	}
	if len(payload.Days) == 0 {
		return payload, fmt.Errorf("数据为空")
	}
	return payload, nil
}

// StartHolidayRefresh 后台按周刷新。启动时先拉一次，失败只记日志、不阻塞启动。
func StartHolidayRefresh() {
	go func() {
		if err := RefreshHolidays(); err != nil {
			common.SysLog(common.LogText("holiday calendar unavailable, weekday-only schedule") + ": " + err.Error())
		} else {
			common.SysLog(common.LogText("holiday calendar loaded"))
		}
		for {
			time.Sleep(HolidayRefreshInterval)
			if err := RefreshHolidays(); err != nil {
				common.SysLog(common.LogText("holiday calendar refresh failed") + ": " + err.Error())
				continue
			}
			common.SysLog(common.LogText("holiday calendar refreshed"))
		}
	}()
}

// HolidaySnapshot 返回当前快照的只读副本，供测试与诊断使用。
func HolidaySnapshot() (offDays map[string]string, workdays map[string]string, loadedAt time.Time) {
	holidayLock.RLock()
	defer holidayLock.RUnlock()
	offDays = make(map[string]string, len(holidayOffDays))
	for key, value := range holidayOffDays {
		offDays[key] = value
	}
	workdays = make(map[string]string, len(holidayWorkdays))
	for key, value := range holidayWorkdays {
		workdays[key] = value
	}
	return offDays, workdays, holidayLoadedAt
}

// SetHolidaySnapshotForTest 覆盖快照，仅供测试。
func SetHolidaySnapshotForTest(offDays, workdays map[string]string) {
	holidayLock.Lock()
	defer holidayLock.Unlock()
	holidayOffDays, holidayWorkdays = offDays, workdays
	holidayLoadedAt = time.Now()
}

// HolidayStatus 返回供健康检查使用的摘要。健康检查只关心「有没有数据」与
// 「多久没更新了」——过期的节假日日历不会报错，只会让判断静默退回按星期，
// 所以必须能被外部观测到。
func HolidayStatus() map[string]any {
	holidayLock.RLock()
	loadedAt := holidayLoadedAt
	offDays := len(holidayOffDays)
	workdays := len(holidayWorkdays)
	holidayLock.RUnlock()
	status := map[string]any{
		"off_days":      offDays,
		"workdays":      workdays,
		"refresh_hours": int(HolidayRefreshInterval.Hours()),
	}
	if loadedAt.IsZero() {
		status["loaded"] = false
		status["age_hours"] = nil
		return status
	}
	status["loaded"] = true
	status["loaded_at"] = loadedAt.Format(time.RFC3339)
	status["age_hours"] = int(time.Since(loadedAt).Hours())
	return status
}

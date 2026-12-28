package plugin

import (
	"assetry/internal/core/appconfig"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
)

const (
	// BuiltinDiaryID 是内置日记扩展的唯一标识。
	BuiltinDiaryID = "dev.assetry.diary"
	// DefaultDiaryDir 与 DSH 的 dsh-diary 插件共用同一本地目录；文字与 _assets 配图一体保存，绝不拆入资产库。
	DefaultDiaryDir   = "/Volumes/Tree/Self-anchor/崔雪扬/日记"
	diaryRoutePrefix  = "/__diary/"
	diaryTagsFile     = "_tags.md"
	diaryTodoDir      = "_todo"
	diaryAssetDir     = "_assets"
	diaryMaxJSONBody  = 4 << 20
	diaryMaxAssetBody = 24 << 20
)

var (
	diaryWeekdays       = [7]string{"星期日", "星期一", "星期二", "星期三", "星期四", "星期五", "星期六"}
	diaryDateRE         = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)
	diaryOldBlockRE     = regexp.MustCompile(`^【[^】]*】\s*$`)
	diaryCardSectionRE  = regexp.MustCompile(`^##\s*卡片\s*$`)
	diaryCardSectionML  = regexp.MustCompile(`(?m)^##\s*卡片\s*$`)
	diaryTagLineRE      = regexp.MustCompile(`^#+[^\s#]+(?:\s+#+[^\s#]+)*$`)
	diaryTodoLineRE     = regexp.MustCompile(`^-\s+\[([ xX])\]\s+(.+)$`)
	diaryWeatherLineRE  = regexp.MustCompile(`^weather:\s*(.*)$`)
	diaryHeadingRE      = regexp.MustCompile(`^#\s`)
	diaryTagsHeaderRE   = regexp.MustCompile(`(?i)^#\s*预设标签\s*$`)
	diaryAssetMimeTypes = map[string]string{
		"png": "image/png", "jpg": "image/jpeg", "jpeg": "image/jpeg", "gif": "image/gif",
		"webp": "image/webp", "svg": "image/svg+xml", "bmp": "image/bmp", "avif": "image/avif",
		"heic": "image/heic", "heif": "image/heif", "tif": "image/tiff", "tiff": "image/tiff",
	}
	diaryGranularities = map[string]bool{"year": true, "month": true, "week": true}
	diaryErrBadRequest = errors.New("bad_request")
)

type (
	diaryCard struct {
		Content string   `json:"content"`
		Tags    []string `json:"tags"`
	}
	diaryDayInfo struct {
		Date   string  `json:"date"`
		Chars  int     `json:"chars"`
		Mtime  float64 `json:"mtime"`
		Broken bool    `json:"broken,omitempty"`
	}
	diaryBestDay struct {
		Date  string `json:"date"`
		Chars int    `json:"chars"`
	}
	diaryStats struct {
		Days       int           `json:"days"`
		TotalFiles int           `json:"totalFiles"`
		Chars      int           `json:"chars"`
		Avg        int           `json:"avg"`
		Streak     int           `json:"streak"`
		Best       *diaryBestDay `json:"best"`
	}
	diaryRangeResult struct {
		Granularity string                  `json:"granularity"`
		Anchor      string                  `json:"anchor"`
		Start       string                  `json:"start"`
		End         string                  `json:"end"`
		Days        map[string]diaryDayInfo `json:"days"`
		Stats       diaryStats              `json:"stats"`
	}
	diaryEntryResult struct {
		Date    string   `json:"date"`
		Exists  bool     `json:"exists"`
		Body    string   `json:"body"`
		Weather string   `json:"weather"`
		Mtime   *float64 `json:"mtime"`
	}
	diaryTodoItem struct {
		Text      string `json:"text"`
		Completed bool   `json:"completed"`
	}
	diaryTodoResult struct {
		Date   string          `json:"date"`
		Exists bool            `json:"exists"`
		Items  []diaryTodoItem `json:"items"`
		Mtime  *float64        `json:"mtime"`
		Error  string          `json:"error,omitempty"`
	}
	diarySplitDoc struct {
		hasTitle   bool
		head, body string
	}
	diaryService struct {
		mu  sync.Mutex
		dir string
		now func() time.Time
	}
)

func diaryBadReq(msg string) error { return fmt.Errorf("%w: %s", diaryErrBadRequest, msg) }
func diaryLines(raw string) []string {
	return strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n")
}
func diaryTrimBody(s string) string {
	return strings.TrimRightFunc(strings.TrimLeft(s, "\n"), unicode.IsSpace)
}
func diaryTodayStr(now time.Time) string { return now.In(time.Local).Format("2006-01-02") }
func diaryFrontmatterEnd(lines []string) int {
	if len(lines) > 0 && lines[0] == "---" {
		for i := 1; i < len(lines); i++ {
			if lines[i] == "---" {
				return i
			}
		}
	}
	return -1
}
func resolveDefaultDiaryDir() string {
	for _, key := range []string{"ASSETRY_DIARY_DIR", "DSH_DIARY_DIR"} {
		if v := strings.TrimSpace(os.Getenv(key)); v != "" {
			return v
		}
	}
	return DefaultDiaryDir
}
func newDiaryService(dir string) *diaryService {
	return &diaryService{dir: filepath.Clean(pick(strings.TrimSpace(dir) == "", resolveDefaultDiaryDir(), dir)), now: time.Now}
}
func (s *diaryService) Dir() string { s.mu.Lock(); defer s.mu.Unlock(); return s.dir }
func (s *diaryService) SetDir(dir string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.dir = filepath.Clean(pick(strings.TrimSpace(dir) == "", resolveDefaultDiaryDir(), dir))
}
func (s *diaryService) nowTime() time.Time { return pick(s.now != nil, s.now, time.Now)() }
func isValidDiaryDate(date string) bool {
	if !diaryDateRE.MatchString(date) {
		return false
	}
	t, err := time.ParseInLocation("2006-01-02", date, time.Local)
	return err == nil && t.Format("2006-01-02") == date
}
func diaryParseDate(date string) (time.Time, error) {
	if !isValidDiaryDate(date) {
		return time.Time{}, diaryBadReq("date 必须是 YYYY-MM-DD")
	}
	return time.ParseInLocation("2006-01-02", date, time.Local)
}
func diaryWeekdayOf(date string) string {
	if t, err := time.ParseInLocation("2006-01-02", date, time.Local); err == nil {
		return diaryWeekdays[t.Weekday()]
	}
	return ""
}
func diaryAddDays(date string, delta int) string {
	if t, err := time.ParseInLocation("2006-01-02", date, time.Local); err == nil {
		return t.AddDate(0, 0, delta).Format("2006-01-02")
	}
	return date
}
func diaryRangeOf(granularity, anchor string) (string, string, error) {
	t, err := diaryParseDate(anchor)
	if err != nil {
		return "", "", diaryBadReq("anchor 必须是 YYYY-MM-DD")
	}
	y, m := t.Year(), int(t.Month())
	switch granularity {
	case "year":
		return fmt.Sprintf("%04d-01-01", y), fmt.Sprintf("%04d-12-31", y), nil
	case "month":
		lastDay := time.Date(y, time.Month(m)+1, 0, 0, 0, 0, 0, time.Local).Day()
		return fmt.Sprintf("%04d-%02d-01", y, m), fmt.Sprintf("%04d-%02d-%02d", y, m, lastDay), nil
	case "week":
		start := t.AddDate(0, 0, -((int(t.Weekday()) + 6) % 7)).Format("2006-01-02")
		return start, diaryAddDays(start, 6), nil
	default:
		return "", "", diaryBadReq("granularity 必须是 year / month / week")
	}
}
func diarySplitDocument(raw string) diarySplitDoc {
	lines := diaryLines(raw)
	fmEnd := diaryFrontmatterEnd(lines)
	start, titleIdx := fmEnd+1, -1
	for i := start; i < len(lines); i++ {
		if strings.TrimSpace(lines[i]) == "" {
			continue
		}
		if diaryHeadingRE.MatchString(lines[i]) {
			titleIdx = i
		}
		break
	}
	if titleIdx == -1 {
		return diarySplitDoc{head: pick(fmEnd >= 0, strings.Join(lines[:max(0, fmEnd+1)], "\n"), ""), body: diaryTrimBody(strings.Join(lines[start:], "\n"))}
	}
	return diarySplitDoc{hasTitle: true, head: strings.Join(lines[:titleIdx+1], "\n"), body: diaryTrimBody(strings.Join(lines[titleIdx+1:], "\n"))}
}
func diaryComposeDoc(date, body string) string {
	text := diaryTrimBody(body)
	head := fmt.Sprintf("---\ncssclasses:\n  - diary\ndate: %s\ntags:\n  - 日记\n---\n\n# %s · %s", date, date, diaryWeekdayOf(date))
	return head + "\n\n" + pick(text == "", "", text+"\n")
}
func diaryReadWeather(raw string) string {
	lines := diaryLines(raw)
	fmEnd := diaryFrontmatterEnd(lines)
	if fmEnd < 0 {
		return ""
	}
	for _, line := range lines[1:fmEnd] {
		if m := diaryWeatherLineRE.FindStringSubmatch(line); m != nil {
			v := strings.TrimSpace(m[1])
			if len(v) > 1 && ((v[0] == '"' && v[len(v)-1] == '"') || (v[0] == '\'' && v[len(v)-1] == '\'')) {
				return v[1 : len(v)-1]
			}
			return v
		}
	}
	return ""
}
func diaryCountChars(body string) int {
	n := 0
	for _, line := range strings.Split(body, "\n") {
		if !diaryOldBlockRE.MatchString(strings.TrimSpace(line)) {
			for _, r := range line {
				if !unicode.IsSpace(r) && r != '\u3000' {
					n++
				}
			}
		}
	}
	return n
}
func diaryCountParagraphs(body string) int {
	n := 0
	for _, line := range strings.Split(body, "\n") {
		if t := strings.TrimSpace(line); t != "" && !diaryOldBlockRE.MatchString(t) {
			n++
		}
	}
	return n
}
func diaryParseCards(body string) []diaryCard {
	lines := diaryLines(body)
	start := slices.IndexFunc(lines, func(l string) bool { return diaryCardSectionRE.MatchString(strings.TrimSpace(l)) })
	if start == -1 {
		if content := strings.TrimSpace(strings.Join(lines, "\n")); content != "" {
			return []diaryCard{{Content: content, Tags: []string{}}}
		}
		return []diaryCard{}
	}
	cards, curIdx := []diaryCard{}, -1
	for _, raw := range lines[start+1:] {
		t := strings.TrimSpace(raw)
		if t == "" {
			continue
		}
		if diaryHeadingRE.MatchString(t) {
			break
		}
		switch {
		case curIdx >= 0 && strings.HasPrefix(raw, "  "):
			cards[curIdx].Content += "\n" + raw[2:]
		case diaryTagLineRE.MatchString(t):
			if curIdx >= 0 {
				for _, part := range strings.Fields(t) {
					if name := strings.TrimSpace(strings.TrimLeft(part, "#")); name != "" && !slices.Contains(cards[curIdx].Tags, name) {
						cards[curIdx].Tags = append(cards[curIdx].Tags, name)
					}
				}
			}
		case strings.HasPrefix(t, "- "):
			cards = append(cards, diaryCard{Content: t[2:], Tags: []string{}})
			curIdx = len(cards) - 1
		case curIdx >= 0:
			cards[curIdx].Content += "\n" + t
		}
	}
	return cards
}
func diarySerializeCards(cards []diaryCard) string {
	out := []string{"## 卡片"}
	for _, c := range cards {
		if strings.TrimSpace(c.Content) == "" {
			continue
		}
		cl := strings.Split(strings.TrimSpace(c.Content), "\n")
		block := []string{"- " + strings.TrimSpace(cl[0])}
		for _, l := range cl[1:] {
			block = append(block, "  "+l)
		}
		out = append(out, strings.Join(block, "\n"))
		var tags []string
		for _, t := range c.Tags {
			if name := strings.TrimSpace(strings.TrimLeft(t, "#")); name != "" && !slices.Contains(tags, "#"+name) {
				tags = append(tags, "#"+name)
			}
		}
		if len(tags) > 0 {
			out = append(out, strings.Join(tags, " "))
		}
	}
	return pick(len(out) == 1, "", strings.Join(out, "\n\n"))
}
func diaryMtimeMs(path string) float64 {
	if st, err := os.Stat(path); err == nil {
		return float64(st.ModTime().UnixNano()) / 1e6
	}
	return 0
}
func (s *diaryService) readEntryLocked(date string) (diaryEntryResult, error) {
	if !isValidDiaryDate(date) {
		return diaryEntryResult{}, diaryBadReq("date 必须是 YYYY-MM-DD")
	}
	file := filepath.Join(s.dir, date+".md")
	rawBytes, err := os.ReadFile(file)
	if err != nil {
		return diaryEntryResult{Date: date}, pick(os.IsNotExist(err), nil, err)
	}
	raw, ms := string(rawBytes), diaryMtimeMs(file)
	return diaryEntryResult{Date: date, Exists: true, Body: diarySplitDocument(raw).body, Weather: diaryReadWeather(raw), Mtime: &ms}, nil
}
func (s *diaryService) readEntry(date string) (diaryEntryResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.readEntryLocked(date)
}
func (s *diaryService) writeEntryLocked(date, body string) (float64, error) {
	if !isValidDiaryDate(date) {
		return 0, diaryBadReq("date 必须是 YYYY-MM-DD")
	}
	file, text := filepath.Join(s.dir, date+".md"), diaryTrimBody(body)
	var next string
	if rawBytes, err := os.ReadFile(file); err == nil {
		sp := diarySplitDocument(string(rawBytes))
		head := sp.head + pick(sp.hasTitle, "", fmt.Sprintf("\n\n# %s · %s", date, diaryWeekdayOf(date)))
		next = head + "\n\n" + pick(text == "", "", text+"\n")
	} else if os.IsNotExist(err) {
		next = diaryComposeDoc(date, text)
	} else {
		return 0, err
	}
	if err := appconfig.WriteConfigFileAtomic(file, []byte(next)); err != nil {
		return 0, err
	}
	return diaryMtimeMs(file), nil
}
func (s *diaryService) writeEntry(date, body string) (float64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.writeEntryLocked(date, body)
}
func (s *diaryService) writeCards(date string, cards []diaryCard) (float64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry, err := s.readEntryLocked(date)
	if err != nil {
		return 0, err
	}
	cardContent, before := diarySerializeCards(cards), entry.Body
	if loc := diaryCardSectionML.FindStringIndex(before); loc != nil {
		before = before[:loc[0]]
	}
	before = strings.TrimSpace(before)
	newBody := pick(before != "" && cardContent != "", before+"\n\n"+cardContent, pick(before != "", before, cardContent))
	return s.writeEntryLocked(date, newBody)
}
func (s *diaryService) setWeather(date, text string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !isValidDiaryDate(date) {
		return "", diaryBadReq("date 必须是 YYYY-MM-DD")
	}
	file, raw := filepath.Join(s.dir, date+".md"), diaryComposeDoc(date, "")
	if rawBytes, err := os.ReadFile(file); err == nil {
		raw = string(rawBytes)
	} else if !os.IsNotExist(err) {
		return "", err
	}
	sp, value := diarySplitDocument(raw), strings.Join(strings.Fields(text), " ")
	var lines []string
	if sp.head != "" {
		lines = strings.Split(sp.head, "\n")
	}
	fmEnd := diaryFrontmatterEnd(lines)
	var nextHead string
	if fmEnd == -1 {
		if value == "" {
			return "", nil
		}
		nextHead = strings.Join(append([]string{"---", "weather: " + strconv.Quote(value), "---"}, lines...), "\n")
	} else {
		fm := []string{"---"}
		for _, l := range lines[1:fmEnd] {
			if !strings.HasPrefix(l, "weather:") {
				fm = append(fm, l)
			}
		}
		if value != "" {
			fm = append(fm, "weather: "+strconv.Quote(value))
		}
		nextHead = strings.Join(append(fm, lines[fmEnd:]...), "\n")
	}
	bodyText := diaryTrimBody(sp.body)
	next := nextHead + "\n\n" + pick(bodyText == "", "", bodyText+"\n")
	return value, appconfig.WriteConfigFileAtomic(file, []byte(next))
}
func (s *diaryService) listRange(granularity, anchor string) (diaryRangeResult, error) {
	if !diaryGranularities[granularity] {
		return diaryRangeResult{}, diaryBadReq("granularity 必须是 year / month / week")
	}
	start, end, err := diaryRangeOf(granularity, anchor)
	if err != nil {
		return diaryRangeResult{}, err
	}
	dir, days := s.Dir(), map[string]diaryDayInfo{}
	if entries, err := os.ReadDir(dir); err == nil {
		for _, ent := range entries {
			name := ent.Name()
			date := strings.TrimSuffix(name, ".md")
			if ent.IsDir() || !strings.HasSuffix(name, ".md") || !isValidDiaryDate(date) || date < start || date > end {
				continue
			}
			file := filepath.Join(dir, name)
			if rawBytes, readErr := os.ReadFile(file); readErr != nil {
				days[date] = diaryDayInfo{Date: date, Broken: true}
			} else {
				days[date] = diaryDayInfo{Date: date, Chars: diaryCountChars(diarySplitDocument(string(rawBytes)).body), Mtime: diaryMtimeMs(file)}
			}
		}
	}
	dates := make([]string, 0, len(days))
	for d := range days {
		dates = append(dates, d)
	}
	sort.Strings(dates)
	withContent, totalChars, streak, run, prev := 0, 0, 0, 0, ""
	var best *diaryBestDay
	for _, d := range dates {
		if ch := days[d].Chars; ch > 0 {
			withContent++
			totalChars += ch
			run = pick(prev != "" && diaryAddDays(prev, 1) == d, run+1, 1)
			streak, prev = max(streak, run), d
			if best == nil || ch > best.Chars {
				best = &diaryBestDay{Date: d, Chars: ch}
			}
		}
	}
	avg := 0
	if withContent > 0 {
		avg = int(math.Round(float64(totalChars) / float64(withContent)))
	}
	return diaryRangeResult{
		Granularity: granularity, Anchor: anchor, Start: start, End: end, Days: days,
		Stats: diaryStats{Days: withContent, TotalFiles: len(dates), Chars: totalChars, Avg: avg, Streak: streak, Best: best},
	}, nil
}
func (s *diaryService) readTagsLocked() []string {
	rawBytes, err := os.ReadFile(filepath.Join(s.dir, diaryTagsFile))
	if err != nil {
		return []string{}
	}
	foundHeader, tags := false, []string{}
	for _, raw := range diaryLines(string(rawBytes)) {
		if line := strings.TrimSpace(raw); line == "" {
			continue
		} else if !foundHeader && diaryTagsHeaderRE.MatchString(line) {
			foundHeader = true
		} else if foundHeader && strings.HasPrefix(line, "#") {
			if name := strings.TrimSpace(strings.TrimLeft(line, "#")); name != "" {
				tags = append(tags, name)
			}
		}
	}
	return tags
}
func (s *diaryService) writeTagsLocked(tags []string) error {
	lines := []string{"---", "cssclasses:", "  - dsh-diary-meta", "title: 预设标签", "---", "", "# 预设标签"}
	for _, name := range tags {
		if trimmed := strings.TrimSpace(name); trimmed != "" {
			lines = append(lines, "#"+trimmed)
		}
	}
	return appconfig.WriteConfigFileAtomic(filepath.Join(s.dir, diaryTagsFile), []byte(strings.Join(lines, "\n")+"\n"))
}
func (s *diaryService) readTags() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.readTagsLocked()
}
func (s *diaryService) addTagName(name string) (bool, error) {
	name = strings.TrimSpace(name)
	if name == "" || !diaryTagLineRE.MatchString("#"+name) {
		return false, diaryBadReq("标签名不能为空或包含非法字符")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	tags := s.readTagsLocked()
	if slices.Contains(tags, name) {
		return false, nil
	}
	return true, s.writeTagsLocked(append(tags, name))
}
func (s *diaryService) removeTagName(name string) (bool, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return false, diaryBadReq("标签名不能为空")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	tags := s.readTagsLocked()
	idx := slices.Index(tags, name)
	if idx < 0 {
		return false, nil
	}
	return true, s.writeTagsLocked(append(tags[:idx], tags[idx+1:]...))
}
func (s *diaryService) todoPath(date string) string {
	return filepath.Join(s.dir, diaryTodoDir, date+".md")
}
func diaryParseTodoContent(raw string) []diaryTodoItem {
	lines, items := diaryLines(raw), []diaryTodoItem{}
	for _, line := range lines[diaryFrontmatterEnd(lines)+1:] {
		if m := diaryTodoLineRE.FindStringSubmatch(strings.TrimSpace(line)); m != nil {
			items = append(items, diaryTodoItem{Text: m[2], Completed: m[1] == "x" || m[1] == "X"})
		}
	}
	return items
}
func (s *diaryService) readTodoLocked(date string) diaryTodoResult {
	if !isValidDiaryDate(date) {
		return diaryTodoResult{Date: date, Items: []diaryTodoItem{}, Error: "date 必须是 YYYY-MM-DD"}
	}
	file := s.todoPath(date)
	rawBytes, err := os.ReadFile(file)
	if err != nil {
		return diaryTodoResult{Date: date, Items: []diaryTodoItem{}, Error: pick(os.IsNotExist(err), "", err.Error())}
	}
	ms := diaryMtimeMs(file)
	return diaryTodoResult{Date: date, Exists: true, Items: diaryParseTodoContent(string(rawBytes)), Mtime: &ms}
}
func (s *diaryService) writeTodoLocked(date string, items []diaryTodoItem) error {
	if !isValidDiaryDate(date) {
		return diaryBadReq("date 必须是 YYYY-MM-DD")
	}
	lines := []string{"---", "cssclasses:", "  - dsh-diary-meta", "title: Todo", "---", "", "# " + date}
	for _, done := range []bool{false, true} {
		prefix := pick(done, "- [x] ", "- [ ] ")
		for _, it := range items {
			if it.Completed == done {
				lines = append(lines, prefix+it.Text)
			}
		}
	}
	return appconfig.WriteConfigFileAtomic(s.todoPath(date), []byte(strings.Join(lines, "\n")+"\n"))
}
func (s *diaryService) readTodo(date string) (diaryTodoResult, error) {
	if !isValidDiaryDate(date) {
		return diaryTodoResult{}, diaryBadReq("date 必须是 YYYY-MM-DD")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.readTodoLocked(date), nil
}
func (s *diaryService) mutateTodo(date string, fn func([]diaryTodoItem) ([]diaryTodoItem, bool)) (bool, error) {
	if !isValidDiaryDate(date) {
		return false, diaryBadReq("date 必须是 YYYY-MM-DD")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	next, changed := fn(s.readTodoLocked(date).Items)
	if !changed {
		return false, nil
	}
	return true, s.writeTodoLocked(date, next)
}
func (s *diaryService) addTodo(date, text string) error {
	if text = strings.TrimSpace(text); !isValidDiaryDate(date) || text == "" {
		return diaryBadReq("date 和 text 都必须提供")
	}
	_, err := s.mutateTodo(date, func(items []diaryTodoItem) ([]diaryTodoItem, bool) {
		return append([]diaryTodoItem{{Text: text}}, items...), true
	})
	return err
}
func (s *diaryService) toggleTodo(date string, index int) (bool, error) {
	return s.mutateTodo(date, func(items []diaryTodoItem) ([]diaryTodoItem, bool) {
		if index < 0 || index >= len(items) {
			return items, false
		}
		items[index].Completed = !items[index].Completed
		return items, true
	})
}
func (s *diaryService) deleteTodo(date string, index int) error {
	_, err := s.mutateTodo(date, func(items []diaryTodoItem) ([]diaryTodoItem, bool) {
		if index < 0 || index >= len(items) {
			return items, false
		}
		return append(items[:index], items[index+1:]...), true
	})
	return err
}
func (s *diaryService) updateTodo(date string, index int, text string) error {
	if text = strings.TrimSpace(text); !isValidDiaryDate(date) || text == "" {
		return diaryBadReq("date、index 和 text 必须提供")
	}
	_, err := s.mutateTodo(date, func(items []diaryTodoItem) ([]diaryTodoItem, bool) {
		if index < 0 || index >= len(items) {
			return items, false
		}
		items[index].Text = text
		return items, true
	})
	return err
}
func diaryRandomToken4() string {
	const chars = "0123456789abcdefghijklmnopqrstuvwxyz"
	var b [4]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "0000"
	}
	for i := range b {
		b[i] = chars[int(b[i])%len(chars)]
	}
	return string(b[:])
}
func (s *diaryService) saveAssetBytes(name string, raw []byte) (string, int, error) {
	ext := strings.ToLower(strings.TrimPrefix(filepath.Ext(name), "."))
	if _, ok := diaryAssetMimeTypes[ext]; !ok {
		return "", 0, diaryBadReq("暂仅支持 png / jpg / gif / webp / svg / bmp / avif / heic / tiff 图片")
	}
	if len(raw) == 0 || len(raw) > diaryMaxAssetBody {
		return "", 0, diaryBadReq(pick(len(raw) == 0, "图片内容为空", "图片超过 24 MiB 上限"))
	}
	s.mu.Lock()
	dir, now := s.dir, s.nowTime().In(time.Local)
	s.mu.Unlock()
	file := fmt.Sprintf("%s-%s.%s", now.Format("20060102-150405"), diaryRandomToken4(), ext)
	if err := appconfig.WriteConfigFileAtomic(filepath.Join(dir, diaryAssetDir, file), raw); err != nil {
		return "", 0, err
	}
	return diaryAssetDir + "/" + file, len(raw), nil
}
func (s *diaryService) saveAsset(name, b64 string) (string, int, error) {
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(b64))
	if err != nil {
		return "", 0, diaryBadReq("图片 base64 解码失败")
	}
	return s.saveAssetBytes(name, raw)
}
func (s *diaryService) SaveAssetFile(absPath string) (string, int, error) {
	p := strings.TrimSpace(absPath)
	if p == "" {
		return "", 0, diaryBadReq("文件路径为空")
	}
	if _, ok := diaryAssetMimeTypes[strings.ToLower(strings.TrimPrefix(filepath.Ext(p), "."))]; !ok {
		return "", 0, diaryBadReq("暂仅支持 png / jpg / gif / webp / svg / bmp / avif / heic / tiff 图片")
	}
	info, err := os.Stat(p)
	if err != nil {
		return "", 0, diaryBadReq("无法读取文件 " + filepath.Base(p))
	}
	if !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > diaryMaxAssetBody {
		return "", 0, diaryBadReq(pick(!info.Mode().IsRegular(), "仅支持拖入单个图片文件（不支持文件夹）", pick(info.Size() <= 0, "图片内容为空", "图片超过 24 MiB 上限")))
	}
	raw, err := os.ReadFile(p)
	if err != nil {
		return "", 0, err
	}
	return s.saveAssetBytes(filepath.Base(p), raw)
}
func diaryRelInside(root, target string) bool {
	rel, err := filepath.Rel(filepath.Clean(root), filepath.Clean(target))
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}
func (s *diaryService) resolveAsset(rel string) (string, string, int64, error) {
	clean := strings.ReplaceAll(strings.TrimSpace(rel), "\\", "/")
	if !strings.HasPrefix(clean, diaryAssetDir+"/") || strings.Contains("/"+clean+"/", "/../") {
		return "", "", 0, diaryBadReq("附图路径不合法")
	}
	dir := s.Dir()
	root, abs := filepath.Join(dir, diaryAssetDir), filepath.Clean(filepath.Join(dir, filepath.FromSlash(clean)))
	if !diaryRelInside(root, abs) {
		return "", "", 0, diaryBadReq("附图路径越界")
	}
	info, err := os.Lstat(abs)
	if err != nil {
		return "", "", 0, pick(os.IsNotExist(err), os.ErrNotExist, err)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return "", "", 0, diaryBadReq("附图路径越界")
	}
	realRoot, err1 := filepath.EvalSymlinks(root)
	realAbs, err2 := filepath.EvalSymlinks(abs)
	if err1 != nil || err2 != nil {
		return "", "", 0, os.ErrNotExist
	}
	if !diaryRelInside(realRoot, realAbs) {
		return "", "", 0, diaryBadReq("附图路径越界")
	}
	mime := diaryAssetMimeTypes[strings.ToLower(strings.TrimPrefix(filepath.Ext(abs), "."))]
	return realAbs, pick(mime == "", "application/octet-stream", mime), info.Size(), nil
}
func (h *Handler) guardDiaryReq(r *http.Request, pluginID string) *httpErr {
	if pluginID != BuiltinDiaryID {
		return &httpErr{http.StatusForbidden, CodePermissionDenied, "仅内置日记扩展可访问日记接口"}
	}
	cid, ok := "", false
	if h.identity != nil {
		cid, _, ok = h.identity(r.Context())
	}
	if !ok || cid != BuiltinDiaryID {
		return &httpErr{http.StatusForbidden, CodePermissionDenied, "身份绑定校验失败：调用页与日记宿主不一致"}
	}
	if h.manager == nil || !h.manager.IsEnabled(BuiltinDiaryID) {
		return &httpErr{http.StatusForbidden, CodeHostUnavailable, "日记扩展未启用或不存在"}
	}
	return nil
}
func readDiaryJSONBody(r *http.Request, limit int64, dst any) error {
	limit = pick(limit <= 0, int64(diaryMaxJSONBody), limit)
	data, err := io.ReadAll(io.LimitReader(r.Body, limit+1))
	if err != nil {
		return diaryBadReq("读取请求体失败")
	}
	if int64(len(data)) > limit {
		return diaryBadReq("请求体过大")
	}
	if len(strings.TrimSpace(string(data))) == 0 {
		return nil
	}
	if json.Unmarshal(data, dst) != nil {
		return diaryBadReq("JSON 解析失败")
	}
	return nil
}
func writeDiaryError(w http.ResponseWriter, status int, msg string) {
	writePluginJSON(w, status, map[string]any{"ok": false, "error": msg})
}
func diaryReply(w http.ResponseWriter, payload map[string]any, err error) *httpErr {
	if err != nil {
		if errors.Is(err, diaryErrBadRequest) {
			writeDiaryError(w, http.StatusBadRequest, strings.TrimPrefix(err.Error(), diaryErrBadRequest.Error()+": "))
		} else {
			writeDiaryError(w, http.StatusInternalServerError, err.Error())
		}
		return nil
	}
	payload["ok"] = true
	writePluginJSON(w, http.StatusOK, payload)
	return nil
}
func (h *Handler) serveDiary(w http.ResponseWriter, r *http.Request, pluginID string) *httpErr {
	if herr := h.guardDiaryReq(r, pluginID); herr != nil {
		return herr
	}
	svc := h.manager.DiaryService()
	if svc == nil {
		return &httpErr{http.StatusServiceUnavailable, CodeHostUnavailable, "日记服务尚未初始化"}
	}
	sub, method := "/"+strings.TrimPrefix(r.URL.Path, diaryRoutePrefix), r.Method
	if sub != "/asset" && !h.limiter.Allow(pluginID) {
		return &httpErr{http.StatusTooManyRequests, CodeRateLimited, "请求过于频繁，请稍后再试"}
	}
	q := r.URL.Query()
	var body struct {
		Date  string      `json:"date"`
		Body  string      `json:"body"`
		Text  string      `json:"text"`
		Name  string      `json:"name"`
		Data  string      `json:"data"`
		Index *int        `json:"index"`
		Cards []diaryCard `json:"cards"`
	}
	dec := func(limit int64) bool {
		if err := readDiaryJSONBody(r, limit, &body); err != nil {
			diaryReply(w, nil, err)
			return false
		}
		return true
	}
	switch method + " " + sub {
	case "GET /meta", "HEAD /meta":
		today := diaryTodayStr(svc.nowTime())
		entry, err := svc.readEntry(today)
		return diaryReply(w, map[string]any{"today": today, "weekday": diaryWeekdayOf(today), "dir": svc.Dir(), "existsToday": entry.Exists}, err)
	case "GET /range":
		g, anchor := pick(q.Get("granularity") == "", "month", q.Get("granularity")), pick(q.Get("anchor") == "", diaryTodayStr(svc.nowTime()), q.Get("anchor"))
		res, err := svc.listRange(g, anchor)
		return diaryReply(w, map[string]any{"granularity": res.Granularity, "anchor": res.Anchor, "start": res.Start, "end": res.End, "days": res.Days, "stats": res.Stats}, err)
	case "GET /month":
		year, errY := strconv.Atoi(q.Get("year"))
		month, errM := strconv.Atoi(q.Get("month"))
		if errY != nil || errM != nil || month < 1 || month > 12 {
			writeDiaryError(w, http.StatusBadRequest, "year / month 参数不合法")
			return nil
		}
		res, err := svc.listRange("month", fmt.Sprintf("%04d-%02d-01", year, month))
		return diaryReply(w, map[string]any{"year": year, "month": month, "days": res.Days}, err)
	case "GET /entry":
		e, err := svc.readEntry(q.Get("date"))
		return diaryReply(w, map[string]any{"date": e.Date, "exists": e.Exists, "body": e.Body, "weather": e.Weather, "mtime": e.Mtime, "chars": diaryCountChars(e.Body), "paragraphs": diaryCountParagraphs(e.Body), "cards": diaryParseCards(e.Body)}, err)
	case "PUT /entry":
		if !dec(diaryMaxJSONBody) {
			return nil
		}
		mtime, err := svc.writeEntry(body.Date, body.Body)
		return diaryReply(w, map[string]any{"date": body.Date, "savedAt": svc.nowTime().In(time.Local).Format("15:04:05"), "mtime": mtime, "chars": diaryCountChars(body.Body), "paragraphs": diaryCountParagraphs(body.Body)}, err)
	case "PUT /weather":
		if !dec(diaryMaxJSONBody) {
			return nil
		}
		weather, err := svc.setWeather(body.Date, body.Text)
		return diaryReply(w, map[string]any{"date": body.Date, "weather": weather}, err)
	case "PUT /cards":
		if !dec(diaryMaxJSONBody) {
			return nil
		}
		mtime, err := svc.writeCards(body.Date, body.Cards)
		return diaryReply(w, map[string]any{"date": body.Date, "mtime": mtime}, err)
	case "POST /asset":
		if !dec(diaryMaxAssetBody) {
			return nil
		}
		rel, bytesLen, err := svc.saveAsset(body.Name, body.Data)
		return diaryReply(w, map[string]any{"path": rel, "bytes": bytesLen}, err)
	case "GET /asset", "HEAD /asset":
		abs, mime, size, err := svc.resolveAsset(q.Get("path"))
		if err != nil {
			if os.IsNotExist(err) {
				writeDiaryError(w, http.StatusNotFound, "附图不存在")
				return nil
			}
			return diaryReply(w, nil, err)
		}
		f, err := os.Open(abs)
		if err != nil {
			writeDiaryError(w, http.StatusNotFound, "附图不存在")
			return nil
		}
		defer f.Close()
		w.Header().Set("Content-Type", mime)
		w.Header().Set("Content-Length", strconv.FormatInt(size, 10))
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusOK)
		if method != http.MethodHead {
			_, _ = io.Copy(w, f)
		}
		return nil
	case "GET /tags":
		return diaryReply(w, map[string]any{"tags": svc.readTags()}, nil)
	case "POST /tags/name":
		if !dec(diaryMaxJSONBody) {
			return nil
		}
		created, err := svc.addTagName(body.Name)
		return diaryReply(w, map[string]any{"created": created}, err)
	case "DELETE /tags/name":
		if !dec(diaryMaxJSONBody) {
			return nil
		}
		deleted, err := svc.removeTagName(body.Name)
		return diaryReply(w, map[string]any{"deleted": deleted}, err)
	case "GET /todo":
		todo, err := svc.readTodo(pick(q.Get("date") == "", diaryTodayStr(svc.nowTime()), q.Get("date")))
		resp := map[string]any{"date": todo.Date, "exists": todo.Exists, "items": todo.Items, "mtime": todo.Mtime}
		if todo.Error != "" {
			resp["error"] = todo.Error
		}
		return diaryReply(w, resp, err)
	case "POST /todo":
		if !dec(diaryMaxJSONBody) {
			return nil
		}
		return diaryReply(w, map[string]any{"date": body.Date}, svc.addTodo(body.Date, body.Text))
	case "POST /todo/toggle", "POST /todo/delete", "POST /todo/update":
		if err := readDiaryJSONBody(r, diaryMaxJSONBody, &body); err != nil || body.Index == nil {
			writeDiaryError(w, http.StatusBadRequest, pick(sub == "/todo/update", "date、index 和 text 必须提供", "date 和 index 必须提供"))
			return nil
		}
		if sub == "/todo/toggle" {
			toggled, err := svc.toggleTodo(body.Date, *body.Index)
			return diaryReply(w, map[string]any{"toggled": toggled, "date": body.Date}, err)
		}
		if sub == "/todo/delete" {
			return diaryReply(w, map[string]any{"date": body.Date}, svc.deleteTodo(body.Date, *body.Index))
		}
		return diaryReply(w, map[string]any{"date": body.Date}, svc.updateTodo(body.Date, *body.Index, body.Text))
	default:
		writeDiaryError(w, http.StatusNotFound, "未知的日记接口")
		return nil
	}
}

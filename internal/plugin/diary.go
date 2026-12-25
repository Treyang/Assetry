package plugin

import (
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
	DefaultDiaryDir = "/Volumes/Tree/Self-anchor/崔雪扬/日记"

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
		"png":  "image/png",
		"jpg":  "image/jpeg",
		"jpeg": "image/jpeg",
		"gif":  "image/gif",
		"webp": "image/webp",
		"svg":  "image/svg+xml",
		"bmp":  "image/bmp",
		"avif": "image/avif",
		"heic": "image/heic",
		"heif": "image/heif",
		"tif":  "image/tiff",
		"tiff": "image/tiff",
	}
	diaryGranularities = map[string]bool{"year": true, "month": true, "week": true}
	diaryErrBadRequest = errors.New("bad_request")
)

type diaryCard struct {
	Content string   `json:"content"`
	Tags    []string `json:"tags"`
}

type diaryDayInfo struct {
	Date   string  `json:"date"`
	Chars  int     `json:"chars"`
	Mtime  float64 `json:"mtime"`
	Broken bool    `json:"broken,omitempty"`
}

type diaryBestDay struct {
	Date  string `json:"date"`
	Chars int    `json:"chars"`
}

type diaryStats struct {
	Days       int           `json:"days"`
	TotalFiles int           `json:"totalFiles"`
	Chars      int           `json:"chars"`
	Avg        int           `json:"avg"`
	Streak     int           `json:"streak"`
	Best       *diaryBestDay `json:"best"`
}

type diaryRangeResult struct {
	Granularity string                  `json:"granularity"`
	Anchor      string                  `json:"anchor"`
	Start       string                  `json:"start"`
	End         string                  `json:"end"`
	Days        map[string]diaryDayInfo `json:"days"`
	Stats       diaryStats              `json:"stats"`
}

type diaryEntryResult struct {
	Date    string   `json:"date"`
	Exists  bool     `json:"exists"`
	Body    string   `json:"body"`
	Weather string   `json:"weather"`
	Mtime   *float64 `json:"mtime"`
}

type diaryTodoItem struct {
	Text      string `json:"text"`
	Completed bool   `json:"completed"`
}

type diaryTodoResult struct {
	Date   string          `json:"date"`
	Exists bool            `json:"exists"`
	Items  []diaryTodoItem `json:"items"`
	Mtime  *float64        `json:"mtime"`
	Error  string          `json:"error,omitempty"`
}

type diarySplitDoc struct {
	hasTitle bool
	head     string
	body     string
}

type diaryService struct {
	mu  sync.Mutex
	dir string
	now func() time.Time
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
	if strings.TrimSpace(dir) == "" {
		dir = resolveDefaultDiaryDir()
	}
	return &diaryService{dir: filepath.Clean(dir), now: time.Now}
}

func (s *diaryService) Dir() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.dir
}

func (s *diaryService) SetDir(dir string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if strings.TrimSpace(dir) == "" {
		s.dir = resolveDefaultDiaryDir()
		return
	}
	s.dir = filepath.Clean(dir)
}

func (s *diaryService) nowTime() time.Time {
	if s.now != nil {
		return s.now()
	}
	return time.Now()
}

func diaryTodayStr(now time.Time) string {
	return now.In(time.Local).Format("2006-01-02")
}

func isValidDiaryDate(date string) bool {
	if !diaryDateRE.MatchString(date) {
		return false
	}
	t, err := time.ParseInLocation("2006-01-02", date, time.Local)
	return err == nil && t.Format("2006-01-02") == date
}

func diaryParseDate(date string) (time.Time, error) {
	if !isValidDiaryDate(date) {
		return time.Time{}, fmt.Errorf("%w: date 必须是 YYYY-MM-DD", diaryErrBadRequest)
	}
	return time.ParseInLocation("2006-01-02", date, time.Local)
}

func diaryWeekdayOf(date string) string {
	t, err := time.ParseInLocation("2006-01-02", date, time.Local)
	if err != nil {
		return ""
	}
	return diaryWeekdays[t.Weekday()]
}

func diaryDaysInMonth(year, month int) int {
	return time.Date(year, time.Month(month)+1, 0, 0, 0, 0, 0, time.Local).Day()
}

func diaryAddDays(date string, delta int) string {
	t, err := time.ParseInLocation("2006-01-02", date, time.Local)
	if err != nil {
		return date
	}
	return t.AddDate(0, 0, delta).Format("2006-01-02")
}

func diaryMondayOf(date string) string {
	t, err := time.ParseInLocation("2006-01-02", date, time.Local)
	if err != nil {
		return date
	}
	dow := int(t.Weekday())
	back := dow - 1
	if dow == 0 {
		back = 6
	}
	return t.AddDate(0, 0, -back).Format("2006-01-02")
}

func diaryRangeOf(granularity, anchor string) (string, string, error) {
	t, err := diaryParseDate(anchor)
	if err != nil {
		return "", "", fmt.Errorf("%w: anchor 必须是 YYYY-MM-DD", diaryErrBadRequest)
	}
	y, m := t.Year(), int(t.Month())
	switch granularity {
	case "year":
		return fmt.Sprintf("%04d-01-01", y), fmt.Sprintf("%04d-12-31", y), nil
	case "month":
		return fmt.Sprintf("%04d-%02d-01", y, m), fmt.Sprintf("%04d-%02d-%02d", y, m, diaryDaysInMonth(y, m)), nil
	case "week":
		start := diaryMondayOf(anchor)
		return start, diaryAddDays(start, 6), nil
	default:
		return "", "", fmt.Errorf("%w: granularity 必须是 year / month / week", diaryErrBadRequest)
	}
}

func diarySplitDocument(raw string) diarySplitDoc {
	lines := strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n")
	fmEnd := -1
	if len(lines) > 0 && lines[0] == "---" {
		for i := 1; i < len(lines); i++ {
			if lines[i] == "---" {
				fmEnd = i
				break
			}
		}
	}
	start := fmEnd + 1
	titleIdx := -1
	for i := start; i < len(lines); i++ {
		if strings.TrimSpace(lines[i]) == "" {
			continue
		}
		if diaryHeadingRE.MatchString(lines[i]) {
			titleIdx = i
		}
		break
	}
	trimBody := func(s string) string {
		s = strings.TrimLeft(s, "\n")
		return strings.TrimRightFunc(s, unicode.IsSpace)
	}
	if titleIdx == -1 {
		head := ""
		if fmEnd >= 0 {
			head = strings.Join(lines[:fmEnd+1], "\n")
		}
		return diarySplitDoc{hasTitle: false, head: head, body: trimBody(strings.Join(lines[start:], "\n"))}
	}
	return diarySplitDoc{
		hasTitle: true,
		head:     strings.Join(lines[:titleIdx+1], "\n"),
		body:     trimBody(strings.Join(lines[titleIdx+1:], "\n")),
	}
}

func diaryComposeDoc(date, body string) string {
	text := strings.TrimRightFunc(strings.TrimLeft(body, "\n"), unicode.IsSpace)
	head := strings.Join([]string{
		"---",
		"cssclasses:",
		"  - diary",
		"date: " + date,
		"tags:",
		"  - 日记",
		"---",
		"",
		fmt.Sprintf("# %s · %s", date, diaryWeekdayOf(date)),
	}, "\n")
	if text == "" {
		return head + "\n\n"
	}
	return head + "\n\n" + text + "\n"
}

func diaryReadWeather(raw string) string {
	lines := strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n")
	if len(lines) == 0 || lines[0] != "---" {
		return ""
	}
	for i := 1; i < len(lines); i++ {
		if lines[i] == "---" {
			break
		}
		m := diaryWeatherLineRE.FindStringSubmatch(lines[i])
		if m == nil {
			continue
		}
		v := strings.TrimSpace(m[1])
		if len(v) > 1 && ((v[0] == '"' && v[len(v)-1] == '"') || (v[0] == '\'' && v[len(v)-1] == '\'')) {
			v = v[1 : len(v)-1]
		}
		return v
	}
	return ""
}

func diaryCountChars(body string) int {
	n := 0
	for _, line := range strings.Split(body, "\n") {
		if diaryOldBlockRE.MatchString(strings.TrimSpace(line)) {
			continue
		}
		for _, r := range line {
			if unicode.IsSpace(r) || r == '\u3000' {
				continue
			}
			n++
		}
	}
	return n
}

func diaryCountParagraphs(body string) int {
	n := 0
	for _, line := range strings.Split(body, "\n") {
		t := strings.TrimSpace(line)
		if t == "" || diaryOldBlockRE.MatchString(t) {
			continue
		}
		n++
	}
	return n
}

func diarySplitTagLine(line string) []string {
	var out []string
	for _, part := range strings.Fields(line) {
		name := strings.TrimSpace(strings.TrimLeft(part, "#"))
		if name != "" && !slices.Contains(out, name) {
			out = append(out, name)
		}
	}
	return out
}

func diaryParseCards(body string) []diaryCard {
	lines := strings.Split(strings.ReplaceAll(body, "\r\n", "\n"), "\n")
	start := -1
	for i, line := range lines {
		if diaryCardSectionRE.MatchString(strings.TrimSpace(line)) {
			start = i + 1
			break
		}
	}
	if start == -1 {
		content := strings.TrimSpace(strings.Join(lines, "\n"))
		if content == "" {
			return []diaryCard{}
		}
		return []diaryCard{{Content: content, Tags: []string{}}}
	}
	cards := []diaryCard{}
	curIdx := -1
	for i := start; i < len(lines); i++ {
		raw := lines[i]
		t := strings.TrimSpace(raw)
		if t == "" {
			continue
		}
		if diaryHeadingRE.MatchString(t) {
			break
		}
		if curIdx >= 0 && strings.HasPrefix(raw, "  ") {
			cards[curIdx].Content += "\n" + raw[2:]
			continue
		}
		if diaryTagLineRE.MatchString(t) {
			if curIdx >= 0 {
				for _, tag := range diarySplitTagLine(t) {
					if !slices.Contains(cards[curIdx].Tags, tag) {
						cards[curIdx].Tags = append(cards[curIdx].Tags, tag)
					}
				}
			}
			continue
		}
		if strings.HasPrefix(t, "- ") {
			cards = append(cards, diaryCard{Content: t[2:], Tags: []string{}})
			curIdx = len(cards) - 1
			continue
		}
		if curIdx >= 0 {
			cards[curIdx].Content += "\n" + t
		}
	}
	return cards
}

func diarySerializeCards(cards []diaryCard) string {
	var valid []diaryCard
	for _, c := range cards {
		if strings.TrimSpace(c.Content) != "" {
			valid = append(valid, c)
		}
	}
	if len(valid) == 0 {
		return ""
	}
	out := []string{"## 卡片"}
	for _, c := range valid {
		contentLines := strings.Split(strings.TrimSpace(c.Content), "\n")
		block := []string{"- " + strings.TrimSpace(contentLines[0])}
		for i := 1; i < len(contentLines); i++ {
			block = append(block, "  "+contentLines[i])
		}
		out = append(out, strings.Join(block, "\n"))
		var tags []string
		for _, t := range c.Tags {
			name := strings.TrimSpace(strings.TrimLeft(t, "#"))
			if name != "" && !slices.Contains(tags, name) {
				tags = append(tags, name)
			}
		}
		if len(tags) > 0 {
			prefixed := make([]string, len(tags))
			for i, t := range tags {
				prefixed[i] = "#" + t
			}
			out = append(out, strings.Join(prefixed, " "))
		}
	}
	return strings.Join(out, "\n\n")
}

func diaryAtomicWrite(target string, data []byte) error {
	dir := filepath.Dir(target)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, "."+filepath.Base(target)+".tmp-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmp)
		}
	}()
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp, target); err != nil {
		return err
	}
	cleanup = false
	return nil
}

func diaryMtimeMs(path string) float64 {
	st, err := os.Stat(path)
	if err != nil {
		return 0
	}
	return float64(st.ModTime().UnixNano()) / 1e6
}

func (s *diaryService) readEntryLocked(date string) (diaryEntryResult, error) {
	if !isValidDiaryDate(date) {
		return diaryEntryResult{}, fmt.Errorf("%w: date 必须是 YYYY-MM-DD", diaryErrBadRequest)
	}
	file := filepath.Join(s.dir, date+".md")
	rawBytes, err := os.ReadFile(file)
	if err != nil {
		if os.IsNotExist(err) {
			return diaryEntryResult{Date: date, Exists: false, Body: "", Weather: "", Mtime: nil}, nil
		}
		return diaryEntryResult{}, err
	}
	raw := string(rawBytes)
	sp := diarySplitDocument(raw)
	ms := diaryMtimeMs(file)
	return diaryEntryResult{Date: date, Exists: true, Body: sp.body, Weather: diaryReadWeather(raw), Mtime: &ms}, nil
}

func (s *diaryService) readEntry(date string) (diaryEntryResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.readEntryLocked(date)
}

func (s *diaryService) writeEntryLocked(date, body string) (float64, error) {
	if !isValidDiaryDate(date) {
		return 0, fmt.Errorf("%w: date 必须是 YYYY-MM-DD", diaryErrBadRequest)
	}
	file := filepath.Join(s.dir, date+".md")
	text := strings.TrimRightFunc(strings.TrimLeft(body, "\n"), unicode.IsSpace)
	var next string
	if rawBytes, err := os.ReadFile(file); err == nil {
		sp := diarySplitDocument(string(rawBytes))
		if sp.hasTitle {
			if text == "" {
				next = sp.head + "\n\n"
			} else {
				next = sp.head + "\n\n" + text + "\n"
			}
		} else {
			title := fmt.Sprintf("# %s · %s", date, diaryWeekdayOf(date))
			if text == "" {
				next = sp.head + "\n\n" + title + "\n\n"
			} else {
				next = sp.head + "\n\n" + title + "\n\n" + text + "\n"
			}
		}
	} else if os.IsNotExist(err) {
		next = diaryComposeDoc(date, text)
	} else {
		return 0, err
	}
	if err := diaryAtomicWrite(file, []byte(next)); err != nil {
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
	cardContent := diarySerializeCards(cards)
	body := entry.Body
	before := body
	if loc := diaryCardSectionML.FindStringIndex(body); loc != nil {
		before = body[:loc[0]]
	}
	before = strings.TrimSpace(before)
	var newBody string
	switch {
	case before != "" && cardContent != "":
		newBody = before + "\n\n" + cardContent
	case before != "":
		newBody = before
	default:
		newBody = cardContent
	}
	return s.writeEntryLocked(date, newBody)
}

func (s *diaryService) setWeather(date, text string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !isValidDiaryDate(date) {
		return "", fmt.Errorf("%w: date 必须是 YYYY-MM-DD", diaryErrBadRequest)
	}
	file := filepath.Join(s.dir, date+".md")
	raw := diaryComposeDoc(date, "")
	if rawBytes, err := os.ReadFile(file); err == nil {
		raw = string(rawBytes)
	} else if !os.IsNotExist(err) {
		return "", err
	}
	sp := diarySplitDocument(raw)
	value := strings.Join(strings.Fields(text), " ")
	var lines []string
	if sp.head != "" {
		lines = strings.Split(sp.head, "\n")
	}
	fmEnd := -1
	if len(lines) > 0 && lines[0] == "---" {
		for i := 1; i < len(lines); i++ {
			if lines[i] == "---" {
				fmEnd = i
				break
			}
		}
	}
	var nextHead string
	if fmEnd == -1 {
		if value == "" {
			return "", nil
		}
		h := append([]string{"---", "weather: " + strconv.Quote(value), "---"}, lines...)
		nextHead = strings.Join(h, "\n")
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
		fm = append(fm, lines[fmEnd:]...)
		nextHead = strings.Join(fm, "\n")
	}
	bodyText := strings.TrimRightFunc(strings.TrimLeft(sp.body, "\n"), unicode.IsSpace)
	next := nextHead + "\n\n"
	if bodyText != "" {
		next += bodyText + "\n"
	}
	if err := diaryAtomicWrite(file, []byte(next)); err != nil {
		return "", err
	}
	return value, nil
}

func (s *diaryService) listRange(granularity, anchor string) (diaryRangeResult, error) {
	if !diaryGranularities[granularity] {
		return diaryRangeResult{}, fmt.Errorf("%w: granularity 必须是 year / month / week", diaryErrBadRequest)
	}
	start, end, err := diaryRangeOf(granularity, anchor)
	if err != nil {
		return diaryRangeResult{}, err
	}
	s.mu.Lock()
	dir := s.dir
	s.mu.Unlock()

	days := map[string]diaryDayInfo{}
	entries, err := os.ReadDir(dir)
	if err == nil {
		for _, ent := range entries {
			if ent.IsDir() {
				continue
			}
			name := ent.Name()
			if !strings.HasSuffix(name, ".md") {
				continue
			}
			date := strings.TrimSuffix(name, ".md")
			if !isValidDiaryDate(date) || date < start || date > end {
				continue
			}
			file := filepath.Join(dir, name)
			rawBytes, readErr := os.ReadFile(file)
			if readErr != nil {
				days[date] = diaryDayInfo{Date: date, Chars: 0, Mtime: 0, Broken: true}
				continue
			}
			sp := diarySplitDocument(string(rawBytes))
			days[date] = diaryDayInfo{Date: date, Chars: diaryCountChars(sp.body), Mtime: diaryMtimeMs(file)}
		}
	}

	dates := make([]string, 0, len(days))
	for d := range days {
		dates = append(dates, d)
	}
	sort.Strings(dates)

	var withContent []string
	totalChars := 0
	streak, run := 0, 0
	prev := ""
	var best *diaryBestDay
	for _, d := range dates {
		ch := days[d].Chars
		if ch <= 0 {
			continue
		}
		withContent = append(withContent, d)
		totalChars += ch
		if prev != "" && diaryAddDays(prev, 1) == d {
			run++
		} else {
			run = 1
		}
		if run > streak {
			streak = run
		}
		prev = d
		if best == nil || ch > best.Chars {
			best = &diaryBestDay{Date: d, Chars: ch}
		}
	}
	avg := 0
	if len(withContent) > 0 {
		avg = int(math.Round(float64(totalChars) / float64(len(withContent))))
	}
	return diaryRangeResult{
		Granularity: granularity,
		Anchor:      anchor,
		Start:       start,
		End:         end,
		Days:        days,
		Stats: diaryStats{
			Days:       len(withContent),
			TotalFiles: len(dates),
			Chars:      totalChars,
			Avg:        avg,
			Streak:     streak,
			Best:       best,
		},
	}, nil
}

func (s *diaryService) tagsPath() string {
	return filepath.Join(s.dir, diaryTagsFile)
}

func (s *diaryService) readTagsLocked() []string {
	rawBytes, err := os.ReadFile(s.tagsPath())
	if err != nil {
		return []string{}
	}
	foundHeader := false
	tags := []string{}
	for _, raw := range strings.Split(strings.ReplaceAll(string(rawBytes), "\r\n", "\n"), "\n") {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		if !foundHeader && diaryTagsHeaderRE.MatchString(line) {
			foundHeader = true
			continue
		}
		if foundHeader && strings.HasPrefix(line, "#") {
			name := strings.TrimSpace(strings.TrimLeft(line, "#"))
			if name != "" {
				tags = append(tags, name)
			}
		}
	}
	return tags
}

func (s *diaryService) writeTagsLocked(tags []string) error {
	lines := []string{
		"---",
		"cssclasses:",
		"  - dsh-diary-meta",
		"title: 预设标签",
		"---",
		"",
		"# 预设标签",
	}
	for _, name := range tags {
		if trimmed := strings.TrimSpace(name); trimmed != "" {
			lines = append(lines, "#"+trimmed)
		}
	}
	return diaryAtomicWrite(s.tagsPath(), []byte(strings.Join(lines, "\n")+"\n"))
}

func (s *diaryService) readTags() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.readTagsLocked()
}

func (s *diaryService) addTagName(name string) (bool, error) {
	name = strings.TrimSpace(name)
	if name == "" || !diaryTagLineRE.MatchString("#"+name) {
		return false, fmt.Errorf("%w: 标签名不能为空或包含非法字符", diaryErrBadRequest)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	tags := s.readTagsLocked()
	if slices.Contains(tags, name) {
		return false, nil
	}
	tags = append(tags, name)
	if err := s.writeTagsLocked(tags); err != nil {
		return false, err
	}
	return true, nil
}

func (s *diaryService) removeTagName(name string) (bool, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return false, fmt.Errorf("%w: 标签名不能为空", diaryErrBadRequest)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	tags := s.readTagsLocked()
	idx := slices.Index(tags, name)
	if idx < 0 {
		return false, nil
	}
	tags = append(tags[:idx], tags[idx+1:]...)
	if err := s.writeTagsLocked(tags); err != nil {
		return false, err
	}
	return true, nil
}

func (s *diaryService) todoPath(date string) string {
	return filepath.Join(s.dir, diaryTodoDir, date+".md")
}

func diaryParseTodoContent(raw string) []diaryTodoItem {
	lines := strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n")
	fmEnd := -1
	if len(lines) > 0 && lines[0] == "---" {
		for i := 1; i < len(lines); i++ {
			if lines[i] == "---" {
				fmEnd = i
				break
			}
		}
	}
	items := []diaryTodoItem{}
	for i := fmEnd + 1; i < len(lines); i++ {
		m := diaryTodoLineRE.FindStringSubmatch(strings.TrimSpace(lines[i]))
		if m == nil {
			continue
		}
		items = append(items, diaryTodoItem{
			Text:      m[2],
			Completed: m[1] == "x" || m[1] == "X",
		})
	}
	return items
}

func (s *diaryService) readTodoLocked(date string) diaryTodoResult {
	if !isValidDiaryDate(date) {
		return diaryTodoResult{Date: date, Exists: false, Items: []diaryTodoItem{}, Error: "date 必须是 YYYY-MM-DD"}
	}
	file := s.todoPath(date)
	rawBytes, err := os.ReadFile(file)
	if err != nil {
		if os.IsNotExist(err) {
			return diaryTodoResult{Date: date, Exists: false, Items: []diaryTodoItem{}, Mtime: nil}
		}
		return diaryTodoResult{Date: date, Exists: false, Items: []diaryTodoItem{}, Mtime: nil, Error: err.Error()}
	}
	ms := diaryMtimeMs(file)
	return diaryTodoResult{Date: date, Exists: true, Items: diaryParseTodoContent(string(rawBytes)), Mtime: &ms}
}

func (s *diaryService) writeTodoLocked(date string, items []diaryTodoItem) error {
	if !isValidDiaryDate(date) {
		return fmt.Errorf("%w: date 必须是 YYYY-MM-DD", diaryErrBadRequest)
	}
	lines := []string{
		"---",
		"cssclasses:",
		"  - dsh-diary-meta",
		"title: Todo",
		"---",
		"",
		"# " + date,
	}
	for _, it := range items {
		if !it.Completed {
			lines = append(lines, "- [ ] "+it.Text)
		}
	}
	for _, it := range items {
		if it.Completed {
			lines = append(lines, "- [x] "+it.Text)
		}
	}
	return diaryAtomicWrite(s.todoPath(date), []byte(strings.Join(lines, "\n")+"\n"))
}

func (s *diaryService) readTodo(date string) (diaryTodoResult, error) {
	if !isValidDiaryDate(date) {
		return diaryTodoResult{}, fmt.Errorf("%w: date 必须是 YYYY-MM-DD", diaryErrBadRequest)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.readTodoLocked(date), nil
}

func (s *diaryService) addTodo(date, text string) error {
	text = strings.TrimSpace(text)
	if !isValidDiaryDate(date) || text == "" {
		return fmt.Errorf("%w: date 和 text 都必须提供", diaryErrBadRequest)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	todo := s.readTodoLocked(date)
	next := append([]diaryTodoItem{{Text: text, Completed: false}}, todo.Items...)
	return s.writeTodoLocked(date, next)
}

func (s *diaryService) toggleTodo(date string, index int) (bool, error) {
	if !isValidDiaryDate(date) {
		return false, fmt.Errorf("%w: date 必须是 YYYY-MM-DD", diaryErrBadRequest)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	todo := s.readTodoLocked(date)
	if index < 0 || index >= len(todo.Items) {
		return false, nil
	}
	todo.Items[index].Completed = !todo.Items[index].Completed
	if err := s.writeTodoLocked(date, todo.Items); err != nil {
		return false, err
	}
	return true, nil
}

func (s *diaryService) deleteTodo(date string, index int) error {
	if !isValidDiaryDate(date) {
		return fmt.Errorf("%w: date 必须是 YYYY-MM-DD", diaryErrBadRequest)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	todo := s.readTodoLocked(date)
	if index < 0 || index >= len(todo.Items) {
		return nil
	}
	next := append(todo.Items[:index], todo.Items[index+1:]...)
	return s.writeTodoLocked(date, next)
}

func (s *diaryService) updateTodo(date string, index int, text string) error {
	text = strings.TrimSpace(text)
	if !isValidDiaryDate(date) || text == "" {
		return fmt.Errorf("%w: date、index 和 text 必须提供", diaryErrBadRequest)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	todo := s.readTodoLocked(date)
	if index < 0 || index >= len(todo.Items) {
		return nil
	}
	todo.Items[index].Text = text
	return s.writeTodoLocked(date, todo.Items)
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
		return "", 0, fmt.Errorf("%w: 暂仅支持 png / jpg / gif / webp / svg / bmp / avif / heic / tiff 图片", diaryErrBadRequest)
	}
	if len(raw) == 0 {
		return "", 0, fmt.Errorf("%w: 图片内容为空", diaryErrBadRequest)
	}
	if len(raw) > diaryMaxAssetBody {
		return "", 0, fmt.Errorf("%w: 图片超过 24 MiB 上限", diaryErrBadRequest)
	}
	s.mu.Lock()
	dir := s.dir
	now := s.nowTime().In(time.Local)
	s.mu.Unlock()
	file := fmt.Sprintf("%s-%s.%s", now.Format("20060102-150405"), diaryRandomToken4(), ext)
	abs := filepath.Join(dir, diaryAssetDir, file)
	if err := diaryAtomicWrite(abs, raw); err != nil {
		return "", 0, err
	}
	return diaryAssetDir + "/" + file, len(raw), nil
}

func (s *diaryService) saveAsset(name, b64 string) (string, int, error) {
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(b64))
	if err != nil {
		return "", 0, fmt.Errorf("%w: 图片 base64 解码失败", diaryErrBadRequest)
	}
	return s.saveAssetBytes(name, raw)
}

func (s *diaryService) SaveAssetFile(absPath string) (string, int, error) {
	p := strings.TrimSpace(absPath)
	if p == "" {
		return "", 0, fmt.Errorf("%w: 文件路径为空", diaryErrBadRequest)
	}
	ext := strings.ToLower(strings.TrimPrefix(filepath.Ext(p), "."))
	if _, ok := diaryAssetMimeTypes[ext]; !ok {
		return "", 0, fmt.Errorf("%w: 暂仅支持 png / jpg / gif / webp / svg / bmp / avif / heic / tiff 图片", diaryErrBadRequest)
	}
	info, err := os.Stat(p)
	if err != nil {
		return "", 0, fmt.Errorf("%w: 无法读取文件 %s", diaryErrBadRequest, filepath.Base(p))
	}
	if !info.Mode().IsRegular() {
		return "", 0, fmt.Errorf("%w: 仅支持拖入单个图片文件（不支持文件夹）", diaryErrBadRequest)
	}
	if info.Size() <= 0 {
		return "", 0, fmt.Errorf("%w: 图片内容为空", diaryErrBadRequest)
	}
	if info.Size() > diaryMaxAssetBody {
		return "", 0, fmt.Errorf("%w: 图片超过 24 MiB 上限", diaryErrBadRequest)
	}
	raw, err := os.ReadFile(p)
	if err != nil {
		return "", 0, err
	}
	return s.saveAssetBytes(filepath.Base(p), raw)
}

func (s *diaryService) resolveAsset(rel string) (string, string, int64, error) {
	clean := strings.ReplaceAll(strings.TrimSpace(rel), "\\", "/")
	if !strings.HasPrefix(clean, diaryAssetDir+"/") || strings.Contains("/"+clean+"/", "/../") {
		return "", "", 0, fmt.Errorf("%w: 附图路径不合法", diaryErrBadRequest)
	}
	s.mu.Lock()
	root := filepath.Join(s.dir, diaryAssetDir)
	s.mu.Unlock()

	abs := filepath.Clean(filepath.Join(s.dir, filepath.FromSlash(clean)))
	relCheck, err := filepath.Rel(root, abs)
	if err != nil || relCheck == ".." || strings.HasPrefix(relCheck, ".."+string(filepath.Separator)) {
		return "", "", 0, fmt.Errorf("%w: 附图路径越界", diaryErrBadRequest)
	}
	info, err := os.Lstat(abs)
	if err != nil {
		if os.IsNotExist(err) {
			return "", "", 0, os.ErrNotExist
		}
		return "", "", 0, err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return "", "", 0, fmt.Errorf("%w: 附图路径越界", diaryErrBadRequest)
	}
	realRoot, err1 := filepath.EvalSymlinks(root)
	realAbs, err2 := filepath.EvalSymlinks(abs)
	if err1 != nil || err2 != nil {
		return "", "", 0, os.ErrNotExist
	}
	rr, err := filepath.Rel(filepath.Clean(realRoot), filepath.Clean(realAbs))
	if err != nil || rr == ".." || strings.HasPrefix(rr, ".."+string(filepath.Separator)) {
		return "", "", 0, fmt.Errorf("%w: 附图路径越界", diaryErrBadRequest)
	}
	ext := strings.ToLower(strings.TrimPrefix(filepath.Ext(abs), "."))
	mime := diaryAssetMimeTypes[ext]
	if mime == "" {
		mime = "application/octet-stream"
	}
	return realAbs, mime, info.Size(), nil
}

func (h *Handler) guardDiaryReq(w http.ResponseWriter, r *http.Request, pluginID string) *httpErr {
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
	if limit <= 0 {
		limit = diaryMaxJSONBody
	}
	data, err := io.ReadAll(io.LimitReader(r.Body, limit+1))
	if err != nil {
		return fmt.Errorf("%w: 读取请求体失败", diaryErrBadRequest)
	}
	if int64(len(data)) > limit {
		return fmt.Errorf("%w: 请求体过大", diaryErrBadRequest)
	}
	if len(strings.TrimSpace(string(data))) == 0 {
		return nil
	}
	if err := json.Unmarshal(data, dst); err != nil {
		return fmt.Errorf("%w: JSON 解析失败", diaryErrBadRequest)
	}
	return nil
}

func writeDiaryError(w http.ResponseWriter, status int, msg string) {
	writePluginJSON(w, status, map[string]any{"ok": false, "error": msg})
}

func handleDiaryError(w http.ResponseWriter, err error) {
	if errors.Is(err, diaryErrBadRequest) {
		msg := strings.TrimPrefix(err.Error(), diaryErrBadRequest.Error()+": ")
		writeDiaryError(w, http.StatusBadRequest, msg)
		return
	}
	writeDiaryError(w, http.StatusInternalServerError, err.Error())
}

func (h *Handler) serveDiary(w http.ResponseWriter, r *http.Request, pluginID string) *httpErr {
	if herr := h.guardDiaryReq(w, r, pluginID); herr != nil {
		return herr
	}
	svc := h.manager.DiaryService()
	if svc == nil {
		return &httpErr{http.StatusServiceUnavailable, CodeHostUnavailable, "日记服务尚未初始化"}
	}
	sub := "/" + strings.TrimPrefix(r.URL.Path, diaryRoutePrefix)
	method := r.Method
	if sub != "/asset" && !h.limiter.Allow(pluginID) {
		return &httpErr{http.StatusTooManyRequests, CodeRateLimited, "请求过于频繁，请稍后再试"}
	}

	switch {
	case sub == "/meta" && (method == http.MethodGet || method == http.MethodHead):
		today := diaryTodayStr(svc.nowTime())
		entry, err := svc.readEntry(today)
		if err != nil {
			handleDiaryError(w, err)
			return nil
		}
		writePluginJSON(w, http.StatusOK, map[string]any{
			"ok":          true,
			"today":       today,
			"weekday":     diaryWeekdayOf(today),
			"dir":         svc.Dir(),
			"existsToday": entry.Exists,
		})
		return nil

	case sub == "/range" && method == http.MethodGet:
		g := r.URL.Query().Get("granularity")
		if g == "" {
			g = "month"
		}
		anchor := r.URL.Query().Get("anchor")
		if anchor == "" {
			anchor = diaryTodayStr(svc.nowTime())
		}
		res, err := svc.listRange(g, anchor)
		if err != nil {
			handleDiaryError(w, err)
			return nil
		}
		writePluginJSON(w, http.StatusOK, map[string]any{
			"ok":          true,
			"granularity": res.Granularity,
			"anchor":      res.Anchor,
			"start":       res.Start,
			"end":         res.End,
			"days":        res.Days,
			"stats":       res.Stats,
		})
		return nil

	case sub == "/month" && method == http.MethodGet:
		year, errY := strconv.Atoi(r.URL.Query().Get("year"))
		month, errM := strconv.Atoi(r.URL.Query().Get("month"))
		if errY != nil || errM != nil || month < 1 || month > 12 {
			writeDiaryError(w, http.StatusBadRequest, "year / month 参数不合法")
			return nil
		}
		anchor := fmt.Sprintf("%04d-%02d-01", year, month)
		res, err := svc.listRange("month", anchor)
		if err != nil {
			handleDiaryError(w, err)
			return nil
		}
		writePluginJSON(w, http.StatusOK, map[string]any{"ok": true, "year": year, "month": month, "days": res.Days})
		return nil

	case sub == "/entry" && method == http.MethodGet:
		date := r.URL.Query().Get("date")
		entry, err := svc.readEntry(date)
		if err != nil {
			handleDiaryError(w, err)
			return nil
		}
		writePluginJSON(w, http.StatusOK, map[string]any{
			"ok":         true,
			"date":       entry.Date,
			"exists":     entry.Exists,
			"body":       entry.Body,
			"weather":    entry.Weather,
			"mtime":      entry.Mtime,
			"chars":      diaryCountChars(entry.Body),
			"paragraphs": diaryCountParagraphs(entry.Body),
			"cards":      diaryParseCards(entry.Body),
		})
		return nil

	case sub == "/entry" && method == http.MethodPut:
		var req struct {
			Date string `json:"date"`
			Body string `json:"body"`
		}
		if err := readDiaryJSONBody(r, diaryMaxJSONBody, &req); err != nil {
			handleDiaryError(w, err)
			return nil
		}
		mtime, err := svc.writeEntry(req.Date, req.Body)
		if err != nil {
			handleDiaryError(w, err)
			return nil
		}
		writePluginJSON(w, http.StatusOK, map[string]any{
			"ok":         true,
			"date":       req.Date,
			"savedAt":    svc.nowTime().In(time.Local).Format("15:04:05"),
			"mtime":      mtime,
			"chars":      diaryCountChars(req.Body),
			"paragraphs": diaryCountParagraphs(req.Body),
		})
		return nil

	case sub == "/weather" && method == http.MethodPut:
		var req struct {
			Date string `json:"date"`
			Text string `json:"text"`
		}
		if err := readDiaryJSONBody(r, diaryMaxJSONBody, &req); err != nil {
			handleDiaryError(w, err)
			return nil
		}
		weather, err := svc.setWeather(req.Date, req.Text)
		if err != nil {
			handleDiaryError(w, err)
			return nil
		}
		writePluginJSON(w, http.StatusOK, map[string]any{"ok": true, "date": req.Date, "weather": weather})
		return nil

	case sub == "/cards" && method == http.MethodPut:
		var req struct {
			Date  string      `json:"date"`
			Cards []diaryCard `json:"cards"`
		}
		if err := readDiaryJSONBody(r, diaryMaxJSONBody, &req); err != nil {
			handleDiaryError(w, err)
			return nil
		}
		mtime, err := svc.writeCards(req.Date, req.Cards)
		if err != nil {
			handleDiaryError(w, err)
			return nil
		}
		writePluginJSON(w, http.StatusOK, map[string]any{"ok": true, "date": req.Date, "mtime": mtime})
		return nil

	case sub == "/asset" && method == http.MethodPost:
		var req struct {
			Name string `json:"name"`
			Data string `json:"data"`
		}
		if err := readDiaryJSONBody(r, diaryMaxAssetBody, &req); err != nil {
			handleDiaryError(w, err)
			return nil
		}
		rel, bytesLen, err := svc.saveAsset(req.Name, req.Data)
		if err != nil {
			handleDiaryError(w, err)
			return nil
		}
		writePluginJSON(w, http.StatusOK, map[string]any{"ok": true, "path": rel, "bytes": bytesLen})
		return nil

	case sub == "/asset" && (method == http.MethodGet || method == http.MethodHead):
		rel := r.URL.Query().Get("path")
		abs, mime, size, err := svc.resolveAsset(rel)
		if err != nil {
			if os.IsNotExist(err) {
				writeDiaryError(w, http.StatusNotFound, "附图不存在")
				return nil
			}
			handleDiaryError(w, err)
			return nil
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

	case sub == "/tags" && method == http.MethodGet:
		writePluginJSON(w, http.StatusOK, map[string]any{"ok": true, "tags": svc.readTags()})
		return nil

	case sub == "/tags/name" && method == http.MethodPost:
		var req struct {
			Name string `json:"name"`
		}
		if err := readDiaryJSONBody(r, diaryMaxJSONBody, &req); err != nil {
			handleDiaryError(w, err)
			return nil
		}
		created, err := svc.addTagName(req.Name)
		if err != nil {
			handleDiaryError(w, err)
			return nil
		}
		writePluginJSON(w, http.StatusOK, map[string]any{"ok": true, "created": created})
		return nil

	case sub == "/tags/name" && method == http.MethodDelete:
		var req struct {
			Name string `json:"name"`
		}
		if err := readDiaryJSONBody(r, diaryMaxJSONBody, &req); err != nil {
			handleDiaryError(w, err)
			return nil
		}
		deleted, err := svc.removeTagName(req.Name)
		if err != nil {
			handleDiaryError(w, err)
			return nil
		}
		writePluginJSON(w, http.StatusOK, map[string]any{"ok": true, "deleted": deleted})
		return nil

	case sub == "/todo" && method == http.MethodGet:
		date := r.URL.Query().Get("date")
		if date == "" {
			date = diaryTodayStr(svc.nowTime())
		}
		todo, err := svc.readTodo(date)
		if err != nil {
			handleDiaryError(w, err)
			return nil
		}
		resp := map[string]any{"ok": true, "date": todo.Date, "exists": todo.Exists, "items": todo.Items, "mtime": todo.Mtime}
		if todo.Error != "" {
			resp["error"] = todo.Error
		}
		writePluginJSON(w, http.StatusOK, resp)
		return nil

	case sub == "/todo" && method == http.MethodPost:
		var req struct {
			Date string `json:"date"`
			Text string `json:"text"`
		}
		if err := readDiaryJSONBody(r, diaryMaxJSONBody, &req); err != nil {
			handleDiaryError(w, err)
			return nil
		}
		if err := svc.addTodo(req.Date, req.Text); err != nil {
			handleDiaryError(w, err)
			return nil
		}
		writePluginJSON(w, http.StatusOK, map[string]any{"ok": true, "date": req.Date})
		return nil

	case sub == "/todo/toggle" && method == http.MethodPost:
		var req struct {
			Date  string `json:"date"`
			Index *int   `json:"index"`
		}
		if err := readDiaryJSONBody(r, diaryMaxJSONBody, &req); err != nil || req.Index == nil {
			writeDiaryError(w, http.StatusBadRequest, "date 和 index 必须提供")
			return nil
		}
		toggled, err := svc.toggleTodo(req.Date, *req.Index)
		if err != nil {
			handleDiaryError(w, err)
			return nil
		}
		writePluginJSON(w, http.StatusOK, map[string]any{"ok": true, "toggled": toggled, "date": req.Date})
		return nil

	case sub == "/todo/delete" && method == http.MethodPost:
		var req struct {
			Date  string `json:"date"`
			Index *int   `json:"index"`
		}
		if err := readDiaryJSONBody(r, diaryMaxJSONBody, &req); err != nil || req.Index == nil {
			writeDiaryError(w, http.StatusBadRequest, "date 和 index 必须提供")
			return nil
		}
		if err := svc.deleteTodo(req.Date, *req.Index); err != nil {
			handleDiaryError(w, err)
			return nil
		}
		writePluginJSON(w, http.StatusOK, map[string]any{"ok": true, "date": req.Date})
		return nil

	case sub == "/todo/update" && method == http.MethodPost:
		var req struct {
			Date  string `json:"date"`
			Index *int   `json:"index"`
			Text  string `json:"text"`
		}
		if err := readDiaryJSONBody(r, diaryMaxJSONBody, &req); err != nil || req.Index == nil {
			writeDiaryError(w, http.StatusBadRequest, "date、index 和 text 必须提供")
			return nil
		}
		if err := svc.updateTodo(req.Date, *req.Index, req.Text); err != nil {
			handleDiaryError(w, err)
			return nil
		}
		writePluginJSON(w, http.StatusOK, map[string]any{"ok": true, "date": req.Date})
		return nil

	default:
		writeDiaryError(w, http.StatusNotFound, "未知的日记接口")
		return nil
	}
}

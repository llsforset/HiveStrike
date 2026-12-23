package console

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"
	"unicode"
)

// Translator translates batches of chat message bodies into targetLang ("zh" or "en")
// using a configured fast-tier LLM with SkipLedger enabled so telemetry stays pure.
type Translator interface {
	TranslateBatch(ctx context.Context, texts map[string]string, targetLang string) (map[string]string, error)
}

type xlateFlight struct {
	done chan struct{}
	val  string
	ok   bool
}

const (
	maxTranslateBody        = 64 << 10
	maxTranslateBatch       = 20
	maxTranslateRunes       = 4000
	maxTranslateCallItems   = 8
	maxTranslateCallRunes   = 4000
	maxTranslateConcurrency = 2
	translateCallTimeout    = 45 * time.Second
)

func looksMostlyChinese(s string) bool {
	han, alpha := 0, 0
	for _, r := range s {
		if unicode.Is(unicode.Han, r) {
			han++
			alpha++
		} else if unicode.IsLetter(r) {
			alpha++
		}
	}
	if alpha == 0 {
		return true
	}
	return float64(han)/float64(alpha) > 0.40
}

func translateCacheKey(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:16])
}

type translateWorkItem struct {
	clientKey string
	cacheKey  string
	text      string
	runes     int
}

func chunkTranslateItems(items []translateWorkItem, maxItems, maxRunes int) [][]translateWorkItem {
	if len(items) == 0 {
		return nil
	}
	if maxItems <= 0 {
		maxItems = 1
	}
	var chunks [][]translateWorkItem
	var cur []translateWorkItem
	curRunes := 0
	for _, it := range items {
		r := it.runes
		if r <= 0 {
			r = len([]rune(it.text))
		}
		if len(cur) > 0 && (len(cur) >= maxItems || (maxRunes > 0 && curRunes+r > maxRunes)) {
			chunks = append(chunks, cur)
			cur = nil
			curRunes = 0
		}
		cur = append(cur, it)
		curRunes += r
	}
	if len(cur) > 0 {
		chunks = append(chunks, cur)
	}
	return chunks
}

func (c *Console) acquireTranslateSlot(ctx context.Context) (func(), error) {
	c.xlateMu.Lock()
	if c.xlateSem == nil {
		c.xlateSem = make(chan struct{}, maxTranslateConcurrency)
	}
	sem := c.xlateSem
	c.xlateMu.Unlock()
	select {
	case sem <- struct{}{}:
		return func() { <-sem }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (c *Console) apiTranslate(w http.ResponseWriter, r *http.Request) {
	if reason, ok := fromTheConsole(r); !ok {
		writeControlError(w, &ControlError{Status: http.StatusForbidden, Reason: reason})
		return
	}
	var in struct {
		Lang  string `json:"lang"`
		Items []struct {
			Key  string `json:"key"`
			Text string `json:"text"`
		} `json:"items"`
	}
	dec := json.NewDecoder(io.LimitReader(r.Body, maxTranslateBody))
	if err := dec.Decode(&in); err != nil {
		writeControlError(w, &ControlError{Status: http.StatusBadRequest, Reason: "请求不是合法的 JSON"})
		return
	}
	lang := strings.ToLower(strings.TrimSpace(in.Lang))
	if lang == "" {
		lang = "zh"
	}
	if lang != "zh" && lang != "en" {
		writeControlError(w, &ControlError{Status: http.StatusBadRequest, Reason: "仅支持 zh 或 en"})
		return
	}
	if len(in.Items) == 0 {
		writeJSON(w, map[string]any{"translations": map[string]string{}, "cached": 0, "translated": 0})
		return
	}
	if len(in.Items) > maxTranslateBatch {
		in.Items = in.Items[:maxTranslateBatch]
	}

	result := make(map[string]string, len(in.Items))
	var pending []translateWorkItem
	cacheKeys := make([]string, 0, len(in.Items))
	for _, it := range in.Items {
		k := strings.TrimSpace(it.Key)
		txt := strings.TrimSpace(it.Text)
		if k == "" || txt == "" {
			continue
		}
		runes := []rune(txt)
		if len(runes) > maxTranslateRunes {
			txt = string(runes[:maxTranslateRunes])
		}
		txt = c.quiet(txt)
		if lang == "zh" && looksMostlyChinese(txt) {
			result[k] = txt
			continue
		}
		ck := translateCacheKey(txt)
		pending = append(pending, translateWorkItem{
			clientKey: k,
			cacheKey:  ck,
			text:      txt,
			runes:     len([]rune(txt)),
		})
		cacheKeys = append(cacheKeys, ck)
	}
	if len(pending) == 0 {
		writeJSON(w, map[string]any{"translations": result, "cached": 0, "translated": 0})
		return
	}

	ctx := r.Context()
	hits, getErr := c.board.GetTranslations(ctx, cacheKeys, lang)
	if getErr != nil {
		c.Logf("[translate] cache read failed: %v", getErr)
	}
	cachedCount := 0
	var misses []translateWorkItem
	for _, p := range pending {
		if v, ok := hits[p.cacheKey]; ok && strings.TrimSpace(v) != "" {
			result[p.clientKey] = c.quiet(v)
			cachedCount++
		} else {
			misses = append(misses, p)
		}
	}
	if len(misses) == 0 {
		writeJSON(w, map[string]any{"translations": result, "cached": cachedCount, "translated": 0})
		return
	}
	if c.translator == nil {
		writeJSON(w, map[string]any{
			"translations": result,
			"cached":       cachedCount,
			"translated":   0,
			"unavailable":  true,
			"reason":       "当前模式未启用在线翻译（已缓存译文正常显示）",
		})
		return
	}

	// Singleflight deduplication per (cacheKey, lang) across concurrent viewers
	// and across duplicate texts inside the same request batch.
	var toCall []translateWorkItem
	var waitList []struct {
		item   translateWorkItem
		flight *xlateFlight
	}
	ownFlights := map[string]*xlateFlight{}

	c.xlateMu.Lock()
	if c.xlateInflight == nil {
		c.xlateInflight = make(map[string]*xlateFlight)
	}
	for _, m := range misses {
		fk := lang + ":" + m.cacheKey
		if fl, ok := c.xlateInflight[fk]; ok {
			waitList = append(waitList, struct {
				item   translateWorkItem
				flight *xlateFlight
			}{item: m, flight: fl})
			continue
		}
		fl := &xlateFlight{done: make(chan struct{})}
		c.xlateInflight[fk] = fl
		ownFlights[fk] = fl
		toCall = append(toCall, m)
	}
	c.xlateMu.Unlock()

	var callErr error
	translatedCount := 0
	if len(toCall) > 0 {
		func() {
			defer func() {
				c.xlateMu.Lock()
				for fk := range ownFlights {
					delete(c.xlateInflight, fk)
				}
				c.xlateMu.Unlock()
				for _, fl := range ownFlights {
					close(fl.done)
				}
			}()
			for _, chunk := range chunkTranslateItems(toCall, maxTranslateCallItems, maxTranslateCallRunes) {
				release, err := c.acquireTranslateSlot(ctx)
				if err != nil {
					callErr = err
					break
				}
				batch := make(map[string]string, len(chunk))
				for _, m := range chunk {
					batch[m.cacheKey] = m.text
				}
				got, err := func() (map[string]string, error) {
					defer release()
					callCtx, cancel := context.WithTimeout(ctx, translateCallTimeout)
					defer cancel()
					return c.translator.TranslateBatch(callCtx, batch, lang)
				}()
				if err != nil {
					callErr = err
					if ctx.Err() != nil {
						break
					}
					continue
				}
				toSave := map[string]string{}
				for _, m := range chunk {
					if v, ok := got[m.cacheKey]; ok && strings.TrimSpace(v) != "" {
						clean := c.quiet(strings.TrimSpace(v))
						fl := ownFlights[lang+":"+m.cacheKey]
						fl.val = clean
						fl.ok = true
						result[m.clientKey] = clean
						toSave[m.cacheKey] = clean
						translatedCount++
					}
				}
				if len(toSave) > 0 {
					if saveErr := c.board.SaveTranslations(context.Background(), toSave, lang); saveErr != nil {
						c.Logf("[translate] cache save failed: %v", saveErr)
					}
				}
			}
		}()
	}

	for _, wItem := range waitList {
		select {
		case <-wItem.flight.done:
			if wItem.flight.ok {
				result[wItem.item.clientKey] = wItem.flight.val
			}
		case <-ctx.Done():
		}
	}

	resp := map[string]any{
		"translations": result,
		"cached":       cachedCount,
		"translated":   translatedCount,
	}
	if callErr != nil && translatedCount == 0 {
		resp["unavailable"] = true
		resp["reason"] = "翻译服务暂时不可用，请检查快速档模型配置或稍后重试"
	}
	writeJSON(w, resp)
}

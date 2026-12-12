// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package sigma

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

const (
	defaultRetrievalChunkSize    = 1000
	defaultRetrievalChunkOverlap = 200
)

var defaultRetrievalSeparators = []string{"\n\n", "\n", " "}

// RetrievalDocument is caller-owned text plus metadata used for retrieval.
type RetrievalDocument struct {
	ID       string         `json:"id,omitempty"`
	Text     string         `json:"text,omitempty"`
	Metadata map[string]any `json:"metadata,omitempty"`
}

// RetrievalChunk is one indexed text chunk.
type RetrievalChunk struct {
	ID         string         `json:"id,omitempty"`
	DocumentID string         `json:"documentID,omitempty"`
	Text       string         `json:"text,omitempty"`
	Metadata   map[string]any `json:"metadata,omitempty"`
	StartByte  int            `json:"startByte,omitempty"`
	EndByte    int            `json:"endByte,omitempty"`
}

// RetrievalResult is one retrieval hit without exposing stored vectors.
type RetrievalResult struct {
	Chunk RetrievalChunk `json:"chunk"`
	Score float64        `json:"score"`
}

// RetrievalSplitterConfig configures deterministic character-based splitting.
type RetrievalSplitterConfig struct {
	ChunkSize     int      `json:"chunkSize,omitempty"`
	ChunkOverlap  int      `json:"chunkOverlap,omitempty"`
	Separators    []string `json:"separators,omitempty"`
	KeepSeparator bool     `json:"keepSeparator,omitempty"`
}

// InMemoryRetrievalIndexConfig configures an in-memory embedding-backed index.
type InMemoryRetrievalIndexConfig struct {
	Splitter   RetrievalSplitterConfig
	Batch      EmbeddingBatchConfig
	Dimensions int
}

// InMemoryRetrievalIndex stores normalized embedding vectors in process memory.
type InMemoryRetrievalIndex struct {
	client *Client
	model  EmbeddingModel
	config InMemoryRetrievalIndexConfig
	opts   []EmbeddingOption

	dimensions int
	items      []indexedRetrievalChunk
}

type indexedRetrievalChunk struct {
	chunk  RetrievalChunk
	vector []float32
}

// NewInMemoryRetrievalIndex constructs an in-memory embedding-backed retrieval index.
func NewInMemoryRetrievalIndex(client *Client, model EmbeddingModel, config InMemoryRetrievalIndexConfig, opts ...EmbeddingOption) *InMemoryRetrievalIndex {
	if client == nil {
		client = defaultClient()
	}
	return &InMemoryRetrievalIndex{
		client: client,
		model:  model,
		config: config,
		opts:   append([]EmbeddingOption(nil), opts...),
	}
}

// SplitRetrievalText splits text into deterministic retrieval chunks.
func SplitRetrievalText(text string, config RetrievalSplitterConfig) ([]RetrievalChunk, error) {
	normalized, err := normalizeRetrievalSplitterConfig(config)
	if err != nil {
		return nil, err
	}
	chunks := splitRetrievalTextNormalized(text, normalized)
	for i := range chunks {
		chunks[i].ID = "chunk-" + strconv.Itoa(i)
	}
	return chunks, nil
}

// SplitRetrievalDocuments splits documents and copies metadata onto each chunk.
func SplitRetrievalDocuments(docs []RetrievalDocument, config RetrievalSplitterConfig) ([]RetrievalChunk, error) {
	normalized, err := normalizeRetrievalSplitterConfig(config)
	if err != nil {
		return nil, err
	}
	var chunks []RetrievalChunk
	for docIndex, doc := range docs {
		docID := doc.ID
		if docID == "" {
			docID = "document-" + strconv.Itoa(docIndex)
		}
		docChunks := splitRetrievalTextNormalized(doc.Text, normalized)
		if len(docChunks) == 0 {
			continue
		}
		chunks = slices.Grow(chunks, len(docChunks))
		for chunkIndex := range docChunks {
			docChunks[chunkIndex].ID = docID + "#" + strconv.Itoa(chunkIndex)
			docChunks[chunkIndex].DocumentID = docID
			docChunks[chunkIndex].Metadata = copyStringAnyMap(doc.Metadata)
			chunks = append(chunks, docChunks[chunkIndex])
		}
	}
	return chunks, nil
}

// AddDocuments splits, embeds, and indexes documents as document inputs.
func (i *InMemoryRetrievalIndex) AddDocuments(ctx context.Context, docs []RetrievalDocument) error {
	if i == nil {
		return retrievalInvalidOptionsError(EmbeddingModel{}, "retrieval index is required")
	}
	chunks, err := SplitRetrievalDocuments(docs, i.config.Splitter)
	if err != nil {
		return err
	}
	return i.addChunks(ctx, chunks, false)
}

// AddChunks embeds and indexes caller-supplied chunks as document inputs.
// Failed or canceled insertions leave items and inferred dimensions unchanged.
func (i *InMemoryRetrievalIndex) AddChunks(ctx context.Context, chunks []RetrievalChunk) error {
	return i.addChunks(ctx, chunks, true)
}

func (i *InMemoryRetrievalIndex) addChunks(ctx context.Context, chunks []RetrievalChunk, clone bool) error {
	if i == nil {
		return retrievalInvalidOptionsError(EmbeddingModel{}, "retrieval index is required")
	}
	if len(chunks) == 0 {
		return nil
	}
	inputs := make([]string, len(chunks))
	indexedChunks := chunks
	if clone {
		indexedChunks = make([]RetrievalChunk, len(chunks))
	}
	for index, chunk := range chunks {
		inputs[index] = chunk.Text
		if clone {
			indexedChunks[index] = cloneRetrievalChunk(chunk)
		}
	}
	result, err := i.client.EmbedBatch(
		ctx,
		i.model,
		EmbeddingRequest{Inputs: inputs, Dimensions: i.config.Dimensions, InputType: EmbeddingInputTypeDocument},
		i.config.Batch,
		i.opts...,
	)
	if err != nil {
		return err
	}
	vectors := orderedEmbeddings(result.Embeddings.Vectors)
	if len(vectors) != len(indexedChunks) {
		return fmt.Errorf("retrieval index: embedding provider returned %d vectors for %d chunks", len(vectors), len(indexedChunks))
	}
	dimensions := i.dimensions
	if i.config.Dimensions != 0 {
		dimensions = i.config.Dimensions
	}
	pending := make([]indexedRetrievalChunk, 0, len(vectors))
	for index, embedding := range vectors {
		if ctx != nil && ctx.Err() != nil {
			return ctx.Err()
		}
		if dimensions == 0 {
			dimensions = len(embedding.Vector)
		}
		if len(embedding.Vector) != dimensions {
			return fmt.Errorf("retrieval index: chunk %d has %d dimensions, expected %d", index, len(embedding.Vector), dimensions)
		}

		if err := normalizeEmbeddingVectorInPlace(embedding.Vector); err != nil {
			return fmt.Errorf("retrieval index: normalize chunk %d: %w", index, err)
		}
		pending = append(pending, indexedRetrievalChunk{
			chunk:  indexedChunks[index],
			vector: embedding.Vector,
		})
	}
	if ctx != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	i.items = append(i.items, pending...)
	i.dimensions = dimensions
	return nil
}

// Search embeds query as a query input and returns cosine-ranked chunks.
func (i *InMemoryRetrievalIndex) Search(ctx context.Context, query string, limit int) ([]RetrievalResult, error) {
	if i == nil {
		return nil, retrievalInvalidOptionsError(EmbeddingModel{}, "retrieval index is required")
	}
	if limit < 0 {
		return nil, retrievalInvalidOptionsError(i.model, "retrieval search limit must be non-negative")
	}
	if limit == 0 || len(i.items) == 0 {
		return nil, nil
	}
	result, err := i.client.EmbedBatch(
		ctx,
		i.model,
		EmbeddingRequest{Inputs: []string{query}, Dimensions: i.config.Dimensions, InputType: EmbeddingInputTypeQuery},
		i.config.Batch,
		i.opts...,
	)
	if err != nil {
		return nil, err
	}
	vectors := orderedEmbeddings(result.Embeddings.Vectors)
	if len(vectors) != 1 {
		return nil, fmt.Errorf("retrieval index: embedding provider returned %d vectors for query", len(vectors))
	}
	queryVector := vectors[0].Vector
	if err := normalizeEmbeddingVectorInPlace(queryVector); err != nil {
		return nil, fmt.Errorf("retrieval index: normalize query: %w", err)
	}

	if limit > len(i.items) {
		limit = len(i.items)
	}
	// Indexed vectors and the query are normalized, so already finite, and
	// only the best limit items are kept rather than sorting all of them.
	best := make(retrievalTopItems, 0, limit)
	for position := range i.items {
		item := &i.items[position]
		if len(item.vector) != len(queryVector) {
			return nil, fmt.Errorf("retrieval index: score chunk %q: %w", item.chunk.ID, ErrEmbeddingVectorDimensionMismatch)
		}
		best.offer(retrievalScoredItem{score: dotProduct(queryVector, item.vector), position: position}, limit)
	}
	results := best.sorted()
	out := make([]RetrievalResult, limit)
	for index := range out {
		scored := results[index]
		out[index] = RetrievalResult{
			Chunk: cloneRetrievalChunk(i.items[scored.position].chunk),
			Score: scored.score,
		}
	}
	return out, nil
}

func orderedEmbeddings(vectors []Embedding) []Embedding {
	for i := 1; i < len(vectors); i++ {
		if vectors[i].Index < vectors[i-1].Index {
			return orderEmbeddingsByIndex(vectors)
		}
	}
	return vectors
}

type retrievalScoredItem struct {
	score    float64
	position int
}

// ranksAbove orders results by descending score, then by insertion order, as
// a stable sort by score does.
func (a retrievalScoredItem) ranksAbove(b retrievalScoredItem) bool {
	if a.score != b.score {
		return a.score > b.score
	}
	return a.position < b.position
}

// retrievalTopItems is a typed min-heap, by rank, of the best items seen so far.
type retrievalTopItems []retrievalScoredItem

// offer keeps item if it is among the best limit items seen so far.
func (h *retrievalTopItems) offer(item retrievalScoredItem, limit int) {
	items := *h
	if len(items) < limit {
		items = append(items, item)
		siftUpTopItems(items, len(items)-1)
		*h = items
		return
	}
	if item.ranksAbove(items[0]) {
		items[0] = item
		siftDownTopItems(items, 0)
	}
}

func siftUpTopItems(items []retrievalScoredItem, i int) {
	for i > 0 {
		parent := (i - 1) / 2
		if !items[parent].ranksAbove(items[i]) {
			break
		}
		items[parent], items[i] = items[i], items[parent]
		i = parent
	}
}

func siftDownTopItems(items []retrievalScoredItem, i int) {
	n := len(items)
	for {
		left := 2*i + 1
		if left >= n {
			break
		}
		worst := left
		if right := left + 1; right < n && items[left].ranksAbove(items[right]) {
			worst = right
		}
		if !items[i].ranksAbove(items[worst]) {
			break
		}
		items[i], items[worst] = items[worst], items[i]
		i = worst
	}
}

// sorted returns the kept items, best first.
func (h retrievalTopItems) sorted() []retrievalScoredItem {
	slices.SortFunc(h, func(a, b retrievalScoredItem) int {
		if a.ranksAbove(b) {
			return -1
		}
		if b.ranksAbove(a) {
			return 1
		}
		return 0
	})
	return h
}

func normalizeRetrievalSplitterConfig(config RetrievalSplitterConfig) (RetrievalSplitterConfig, error) {
	defaultOverlap := config.ChunkSize == 0 && config.ChunkOverlap == 0
	if config.ChunkSize < 0 {
		return RetrievalSplitterConfig{}, retrievalInvalidOptionsError(EmbeddingModel{}, "retrieval chunk size must be positive")
	}
	if config.ChunkOverlap < 0 {
		return RetrievalSplitterConfig{}, retrievalInvalidOptionsError(EmbeddingModel{}, "retrieval chunk overlap must be non-negative")
	}
	if config.ChunkSize == 0 {
		config.ChunkSize = defaultRetrievalChunkSize
	}
	if defaultOverlap {
		config.ChunkOverlap = defaultRetrievalChunkOverlap
	}
	if config.ChunkOverlap >= config.ChunkSize {
		return RetrievalSplitterConfig{}, retrievalInvalidOptionsError(EmbeddingModel{}, "retrieval chunk overlap must be smaller than chunk size")
	}
	if len(config.Separators) == 0 {
		config.Separators = defaultRetrievalSeparators
	}
	return config, nil
}

func splitRetrievalTextNormalized(text string, config RetrievalSplitterConfig) []RetrievalChunk {
	if text == "" {
		return nil
	}
	if isASCII(text) {
		return splitRetrievalASCII(text, config)
	}
	return splitRetrievalUTF8(text, config)
}

func isASCII(s string) bool {
	i := 0
	for ; i+8 <= len(s); i += 8 {
		if (s[i] | s[i+1] | s[i+2] | s[i+3] | s[i+4] | s[i+5] | s[i+6] | s[i+7]) >= utf8.RuneSelf {
			return false
		}
	}
	for ; i < len(s); i++ {
		if s[i] >= utf8.RuneSelf {
			return false
		}
	}
	return true
}

func splitRetrievalASCII(text string, config RetrievalSplitterConfig) []RetrievalChunk {
	total := len(text)
	var chunks []RetrievalChunk
	start := 0
	for start < total {
		end := min(start+config.ChunkSize, total)
		if end < total {
			end = preferredEndASCII(text, start, end, config)
		}
		if end <= start {
			end = start + 1
		}
		// Whitespace-only chunks carry nothing to retrieve and fail embedding.
		if strings.TrimSpace(text[start:end]) != "" {
			chunks = append(chunks, RetrievalChunk{
				Text:      text[start:end],
				StartByte: start,
				EndByte:   end,
			})
		}
		if end == total {
			break
		}
		// A chunk shorter than the overlap is not overlapped; restarting one
		// rune later would emit its suffixes as separate chunks.
		nextStart := end - config.ChunkOverlap
		if nextStart <= start {
			nextStart = end
		}
		start = nextStart
	}
	return chunks
}

func preferredEndASCII(text string, start, maxEnd int, config RetrievalSplitterConfig) int {
	window := text[start:maxEnd]
	for _, separator := range config.Separators {
		if separator == "" {
			continue
		}
		offset := strings.LastIndex(window, separator)
		if offset <= 0 {
			continue
		}
		splitByte := start + offset
		if config.KeepSeparator {
			splitByte += len(separator)
		}
		if splitByte > start {
			return splitByte
		}
	}
	return maxEnd
}

// runeWindow maintains byte offsets only for runes within the active chunk
// window, bounding splitter memory to O(ChunkSize) instead of O(len(text)).
type runeWindow struct {
	text     string
	baseRune int
	offsets  []int
	eof      bool
}

func newRuneWindow(text string, chunkSize int) runeWindow {
	offsets := make([]int, 1, min(len(text)+1, chunkSize*2+2))
	offsets[0] = 0
	return runeWindow{text: text, offsets: offsets}
}

func (w *runeWindow) loadedRunes() int {
	return w.baseRune + len(w.offsets) - 1
}

func (w *runeWindow) ensure(targetRune int) {
	if w.eof {
		return
	}
	pos := w.offsets[len(w.offsets)-1]
	for w.loadedRunes() < targetRune && pos < len(w.text) {
		if w.text[pos] < utf8.RuneSelf {
			pos++
		} else {
			// DecodeRuneInString reports the bytes consumed, which is 1 for an
			// invalid byte even though utf8.RuneError itself encodes as 3.
			_, size := utf8.DecodeRuneInString(w.text[pos:])
			pos += size
		}
		w.offsets = append(w.offsets, pos)
	}
	if pos >= len(w.text) {
		w.eof = true
	}
}

func (w *runeWindow) byteAt(runeIdx int) int {
	return w.offsets[runeIdx-w.baseRune]
}

func (w *runeWindow) atEnd(runeIdx int) bool {
	return w.eof && runeIdx == w.loadedRunes()
}

func (w *runeWindow) discardBefore(runeIdx int, threshold int) {
	drop := runeIdx - w.baseRune
	if drop < threshold {
		return
	}
	remaining := len(w.offsets) - drop
	copy(w.offsets[:remaining], w.offsets[drop:])
	w.offsets = w.offsets[:remaining]
	w.baseRune = runeIdx
}

func (w *runeWindow) runeIndexAtByte(byteIndex int, minRune, maxRune int) int {
	slice := w.offsets[minRune-w.baseRune : maxRune-w.baseRune+1]
	idx := sort.Search(len(slice), func(i int) bool {
		return slice[i] >= byteIndex
	})
	return minRune + idx
}

func splitRetrievalUTF8(text string, config RetrievalSplitterConfig) []RetrievalChunk {
	win := newRuneWindow(text, config.ChunkSize)
	var chunks []RetrievalChunk
	startRune := 0
	for {
		win.ensure(startRune + config.ChunkSize + 1)
		if win.atEnd(startRune) {
			break
		}
		endRune := min(startRune+config.ChunkSize, win.loadedRunes())
		if !win.atEnd(endRune) {
			endRune = preferredEndUTF8(&win, text, startRune, endRune, config)
		}
		if endRune <= startRune {
			endRune = startRune + 1
		}
		startByte := win.byteAt(startRune)
		endByte := win.byteAt(endRune)
		// Whitespace-only chunks carry nothing to retrieve and fail embedding.
		if strings.TrimSpace(text[startByte:endByte]) != "" {
			chunks = append(chunks, RetrievalChunk{
				Text:      text[startByte:endByte],
				StartByte: startByte,
				EndByte:   endByte,
			})
		}
		if win.atEnd(endRune) {
			break
		}
		// A chunk shorter than the overlap is not overlapped; restarting one
		// rune later would emit its suffixes as separate chunks.
		nextStart := endRune - config.ChunkOverlap
		if nextStart <= startRune {
			nextStart = endRune
		}
		startRune = nextStart
		win.discardBefore(startRune, config.ChunkSize)
	}
	return chunks
}

func preferredEndUTF8(win *runeWindow, text string, startRune, maxEndRune int, config RetrievalSplitterConfig) int {
	startByte := win.byteAt(startRune)
	endByte := win.byteAt(maxEndRune)
	window := text[startByte:endByte]
	for _, separator := range config.Separators {
		if separator == "" {
			continue
		}
		offset := strings.LastIndex(window, separator)
		if offset <= 0 {
			continue
		}
		splitByte := startByte + offset
		if config.KeepSeparator {
			splitByte += len(separator)
		}
		if splitRune := win.runeIndexAtByte(splitByte, startRune, maxEndRune); splitRune > startRune {
			return splitRune
		}
	}
	return maxEndRune
}

func cloneRetrievalChunk(chunk RetrievalChunk) RetrievalChunk {
	chunk.Metadata = copyStringAnyMap(chunk.Metadata)
	return chunk
}

func retrievalInvalidOptionsError(model EmbeddingModel, message string) error {
	return &Error{
		Code:     ErrorInvalidOptions,
		Message:  message,
		Provider: model.Provider,
		Model:    model.ID,
	}
}

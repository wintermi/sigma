// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package sigma

import (
	"container/heap"
	"context"
	"fmt"
	"sort"
	"strings"
	"unicode/utf8"
)

const (
	defaultRetrievalChunkSize    = 1000
	defaultRetrievalChunkOverlap = 200
)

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

type retrievalSplitter struct {
	config     RetrievalSplitterConfig
	separators []string
	// starts holds the byte offset of each rune, then the text's length, so
	// rune i spans starts[i] to starts[i+1].
	starts []int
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
	splitter, err := newRetrievalSplitter(text, config)
	if err != nil {
		return nil, err
	}
	chunks := splitter.split(text)
	for i := range chunks {
		chunks[i].ID = fmt.Sprintf("chunk-%d", i)
	}
	return chunks, nil
}

// SplitRetrievalDocuments splits documents and copies metadata onto each chunk.
func SplitRetrievalDocuments(docs []RetrievalDocument, config RetrievalSplitterConfig) ([]RetrievalChunk, error) {
	var chunks []RetrievalChunk
	for docIndex, doc := range docs {
		docID := doc.ID
		if docID == "" {
			docID = fmt.Sprintf("document-%d", docIndex)
		}
		docChunks, err := SplitRetrievalText(doc.Text, config)
		if err != nil {
			return nil, err
		}
		for chunkIndex := range docChunks {
			docChunks[chunkIndex].ID = fmt.Sprintf("%s#%d", docID, chunkIndex)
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
	return i.AddChunks(ctx, chunks)
}

// AddChunks embeds and indexes caller-supplied chunks as document inputs.
// Failed or canceled insertions leave items and inferred dimensions unchanged.
func (i *InMemoryRetrievalIndex) AddChunks(ctx context.Context, chunks []RetrievalChunk) error {
	if i == nil {
		return retrievalInvalidOptionsError(EmbeddingModel{}, "retrieval index is required")
	}
	if len(chunks) == 0 {
		return nil
	}
	inputs := make([]string, len(chunks))
	indexedChunks := make([]RetrievalChunk, len(chunks))
	for index, chunk := range chunks {
		inputs[index] = chunk.Text
		indexedChunks[index] = cloneRetrievalChunk(chunk)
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
	vectors := orderEmbeddingsByIndex(result.Embeddings.Vectors)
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

		normalized, err := NormalizeEmbeddingVector(embedding.Vector)
		if err != nil {
			return fmt.Errorf("retrieval index: normalize chunk %d: %w", index, err)
		}
		pending = append(pending, indexedRetrievalChunk{
			chunk:  indexedChunks[index],
			vector: normalized,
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
	vectors := orderEmbeddingsByIndex(result.Embeddings.Vectors)
	if len(vectors) != 1 {
		return nil, fmt.Errorf("retrieval index: embedding provider returned %d vectors for query", len(vectors))
	}
	queryVector, err := NormalizeEmbeddingVector(vectors[0].Vector)
	if err != nil {
		return nil, fmt.Errorf("retrieval index: normalize query: %w", err)
	}

	if limit > len(i.items) {
		limit = len(i.items)
	}
	// Indexed vectors and the query are normalized, so already finite, and
	// only the best limit items are kept rather than sorting all of them.
	best := make(retrievalTopItems, 0, limit)
	for position, item := range i.items {
		if len(item.vector) != len(queryVector) {
			return nil, fmt.Errorf("retrieval index: score chunk %q: %w", item.chunk.ID, ErrEmbeddingVectorDimensionMismatch)
		}
		best.offer(retrievalScoredItem{item: item, score: dotProduct(queryVector, item.vector), position: position}, limit)
	}
	results := best.sorted()
	out := make([]RetrievalResult, limit)
	for index := range out {
		out[index] = RetrievalResult{
			Chunk: cloneRetrievalChunk(results[index].item.chunk),
			Score: results[index].score,
		}
	}
	return out, nil
}

type retrievalScoredItem struct {
	item     indexedRetrievalChunk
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

// retrievalTopItems is a min-heap, by rank, of the best items seen so far.
type retrievalTopItems []retrievalScoredItem

func (h retrievalTopItems) Len() int           { return len(h) }
func (h retrievalTopItems) Less(i, j int) bool { return h[j].ranksAbove(h[i]) }
func (h retrievalTopItems) Swap(i, j int)      { h[i], h[j] = h[j], h[i] }
func (h *retrievalTopItems) Push(x any) {
	item, _ := x.(retrievalScoredItem)
	*h = append(*h, item)
}

func (h *retrievalTopItems) Pop() any {
	old := *h
	item := old[len(old)-1]
	*h = old[:len(old)-1]
	return item
}

// offer keeps item if it is among the best limit items seen so far.
func (h *retrievalTopItems) offer(item retrievalScoredItem, limit int) {
	if h.Len() < limit {
		heap.Push(h, item)
		return
	}
	if item.ranksAbove((*h)[0]) {
		(*h)[0] = item
		heap.Fix(h, 0)
	}
}

// sorted returns the kept items, best first.
func (h retrievalTopItems) sorted() []retrievalScoredItem {
	sort.Slice(h, func(i, j int) bool { return h[i].ranksAbove(h[j]) })
	return h
}

func newRetrievalSplitter(text string, config RetrievalSplitterConfig) (retrievalSplitter, error) {
	config, err := normalizeRetrievalSplitterConfig(config)
	if err != nil {
		return retrievalSplitter{}, err
	}
	return retrievalSplitter{
		config:     config,
		separators: config.Separators,
		starts:     retrievalRuneStarts(text),
	}, nil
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
		config.Separators = []string{"\n\n", "\n", " "}
	}
	return config, nil
}

// runes returns the number of runes in the text.
func (s retrievalSplitter) runes() int {
	return len(s.starts) - 1
}

func (s retrievalSplitter) split(text string) []RetrievalChunk {
	if text == "" || s.runes() <= 0 {
		return nil
	}
	var chunks []RetrievalChunk
	startRune := 0
	for startRune < s.runes() {
		endRune := startRune + s.config.ChunkSize
		if endRune > s.runes() {
			endRune = s.runes()
		}
		if endRune < s.runes() {
			endRune = s.preferredEndRune(text, startRune, endRune)
		}
		if endRune <= startRune {
			endRune = startRune + 1
		}
		startByte := s.starts[startRune]
		endByte := s.starts[endRune]
		// Whitespace-only chunks carry nothing to retrieve and fail embedding.
		if strings.TrimSpace(text[startByte:endByte]) != "" {
			chunks = append(chunks, RetrievalChunk{
				Text:      text[startByte:endByte],
				StartByte: startByte,
				EndByte:   endByte,
			})
		}
		if endRune == s.runes() {
			break
		}
		// A chunk shorter than the overlap is not overlapped; restarting one
		// rune later would emit its suffixes as separate chunks.
		nextStart := endRune - s.config.ChunkOverlap
		if nextStart <= startRune {
			nextStart = endRune
		}
		startRune = nextStart
	}
	return chunks
}

func (s retrievalSplitter) preferredEndRune(text string, startRune, maxEndRune int) int {
	startByte := s.starts[startRune]
	endByte := s.starts[maxEndRune]
	window := text[startByte:endByte]
	for _, separator := range s.separators {
		if separator == "" {
			continue
		}
		offset := strings.LastIndex(window, separator)
		if offset <= 0 {
			continue
		}
		splitByte := startByte + offset
		if s.config.KeepSeparator {
			splitByte += len(separator)
		}
		if splitRune := s.runeIndexAtByte(splitByte); splitRune > startRune {
			return splitRune
		}
	}
	return maxEndRune
}

func (s retrievalSplitter) runeIndexAtByte(byteIndex int) int {
	return sort.Search(s.runes(), func(index int) bool {
		return s.starts[index] >= byteIndex
	})
}

// retrievalRuneStarts returns each rune's byte offset followed by the text's
// length. It stores one offset per rune, sized by the rune count: a start and
// end pair per byte took 16 times the document's size.
func retrievalRuneStarts(text string) []int {
	starts := make([]int, 0, utf8.RuneCountInString(text)+1)
	for start := 0; start < len(text); {
		starts = append(starts, start)
		// DecodeRuneInString reports the bytes consumed, which is 1 for an
		// invalid byte even though utf8.RuneError itself encodes as 3.
		_, size := utf8.DecodeRuneInString(text[start:])
		start += size
	}
	return append(starts, len(text))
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

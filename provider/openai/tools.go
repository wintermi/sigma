// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package openai

import "github.com/wintermi/sigma"

const providerToolOptionTypeKey = "type"

// Tools provides factories for OpenAI Responses provider-defined tools.
var Tools = struct {
	WebSearch       func(opts ...WebSearchOption) sigma.Tool
	CodeInterpreter func(opts ...CodeInterpreterOption) sigma.Tool
	FileSearch      func(opts ...FileSearchOption) sigma.Tool
	ImageGeneration func(opts ...ImageGenerationOption) sigma.Tool
}{
	WebSearch:       webSearchTool,
	CodeInterpreter: codeInterpreterTool,
	FileSearch:      fileSearchTool,
	ImageGeneration: imageGenerationTool,
}

// WebSearchOption configures OpenAI web search.
type WebSearchOption func(*webSearchConfig)

type webSearchConfig struct {
	searchContextSize string
	userLocation      *WebSearchLocation
	filters           *WebSearchFilters
	externalWebAccess *bool
}

// WebSearchLocation configures approximate user location for search.
type WebSearchLocation struct {
	Country  string
	City     string
	Region   string
	Timezone string
}

// WebSearchFilters configures search result filtering.
type WebSearchFilters struct {
	AllowedDomains []string
}

// WithSearchContextSize sets search_context_size, how much retrieved context
// the search adds to the request, such as "low", "medium", or "high".
func WithSearchContextSize(size string) WebSearchOption {
	return func(config *webSearchConfig) { config.searchContextSize = size }
}

// WithUserLocation sends an approximate user location so results can be
// localised. Empty fields are omitted.
func WithUserLocation(location WebSearchLocation) WebSearchOption {
	return func(config *webSearchConfig) { config.userLocation = &location }
}

// WithSearchFilters limits results to the filters' allowed domains. Filters
// with no allowed domains are not sent.
func WithSearchFilters(filters WebSearchFilters) WebSearchOption {
	return func(config *webSearchConfig) { config.filters = &filters }
}

// WithExternalWebAccess sets external_web_access. false restricts the search
// to cached content instead of fetching live pages.
func WithExternalWebAccess(enabled bool) WebSearchOption {
	return func(config *webSearchConfig) { config.externalWebAccess = &enabled }
}

func webSearchTool(opts ...WebSearchOption) sigma.Tool {
	config := webSearchConfig{}
	for _, opt := range opts {
		opt(&config)
	}
	options := make(map[string]any)
	if config.searchContextSize != "" {
		options["search_context_size"] = config.searchContextSize
	}
	if config.userLocation != nil {
		location := map[string]any{providerToolOptionTypeKey: "approximate"}
		if config.userLocation.Country != "" {
			location["country"] = config.userLocation.Country
		}
		if config.userLocation.City != "" {
			location["city"] = config.userLocation.City
		}
		if config.userLocation.Region != "" {
			location["region"] = config.userLocation.Region
		}
		if config.userLocation.Timezone != "" {
			location["timezone"] = config.userLocation.Timezone
		}
		options["user_location"] = location
	}
	if config.filters != nil && len(config.filters.AllowedDomains) > 0 {
		options["filters"] = map[string]any{"allowed_domains": config.filters.AllowedDomains}
	}
	if config.externalWebAccess != nil {
		options["external_web_access"] = *config.externalWebAccess
	}
	return providerTool("web_search", "web_search", options)
}

// CodeInterpreterOption configures OpenAI code interpreter.
type CodeInterpreterOption func(*codeInterpreterConfig)

type codeInterpreterConfig struct {
	container any
}

// CodeInterpreterContainer configures an auto-provisioned code interpreter container.
type CodeInterpreterContainer struct {
	FileIDs []string
}

// WithContainerID runs code in an existing container, identified by ID.
func WithContainerID(id string) CodeInterpreterOption {
	return func(config *codeInterpreterConfig) { config.container = id }
}

// WithContainerFiles runs code in an auto-provisioned container preloaded
// with the container's files. Without a container option, Sigma requests an
// empty auto container.
func WithContainerFiles(container *CodeInterpreterContainer) CodeInterpreterOption {
	return func(config *codeInterpreterConfig) { config.container = container }
}

func codeInterpreterTool(opts ...CodeInterpreterOption) sigma.Tool {
	config := codeInterpreterConfig{}
	for _, opt := range opts {
		opt(&config)
	}
	options := make(map[string]any)
	switch container := config.container.(type) {
	case string:
		options["container"] = container
	case *CodeInterpreterContainer:
		options["container"] = map[string]any{
			providerToolOptionTypeKey: "auto",
			"file_ids":                container.FileIDs,
		}
	default:
		options["container"] = map[string]any{providerToolOptionTypeKey: "auto"}
	}
	return providerTool("code_interpreter", "code_interpreter", options)
}

// FileSearchOption configures OpenAI file search.
type FileSearchOption func(*fileSearchConfig)

type fileSearchConfig struct {
	vectorStoreIDs []string
	maxNumResults  int
	ranking        *FileSearchRanking
	filters        FileSearchFilter
}

// FileSearchRanking configures how file search ranks results. Zero fields are
// omitted.
type FileSearchRanking struct {
	Ranker         string
	ScoreThreshold float64
}

// FileSearchComparisonFilter matches files whose attribute Key compares to
// Value using Type, such as "eq", "ne", "gt", "gte", "lt", or "lte".
type FileSearchComparisonFilter struct {
	Key   string
	Type  string
	Value any
}

// FileSearchCompoundFilter combines Filters with Type, "and" or "or".
type FileSearchCompoundFilter struct {
	Type    string
	Filters []FileSearchFilter
}

// FileSearchFilter is a file search attribute filter: a
// *FileSearchComparisonFilter or a *FileSearchCompoundFilter.
type FileSearchFilter interface {
	fileSearchFilter()
}

func (*FileSearchComparisonFilter) fileSearchFilter() {}
func (*FileSearchCompoundFilter) fileSearchFilter()   {}

// WithVectorStoreIDs sets the vector stores to search.
func WithVectorStoreIDs(ids ...string) FileSearchOption {
	return func(config *fileSearchConfig) { config.vectorStoreIDs = ids }
}

// WithMaxNumResults caps the number of results returned. Values below 1 are
// not sent.
func WithMaxNumResults(results int) FileSearchOption {
	return func(config *fileSearchConfig) { config.maxNumResults = results }
}

// WithRanking sets the ranking options.
func WithRanking(ranking FileSearchRanking) FileSearchOption {
	return func(config *fileSearchConfig) { config.ranking = &ranking }
}

// WithFileSearchFilters restricts the search to files matching filters.
func WithFileSearchFilters(filters FileSearchFilter) FileSearchOption {
	return func(config *fileSearchConfig) { config.filters = filters }
}

func fileSearchTool(opts ...FileSearchOption) sigma.Tool {
	config := fileSearchConfig{}
	for _, opt := range opts {
		opt(&config)
	}
	options := make(map[string]any)
	if len(config.vectorStoreIDs) > 0 {
		options["vector_store_ids"] = config.vectorStoreIDs
	}
	if config.maxNumResults > 0 {
		options["max_num_results"] = config.maxNumResults
	}
	if config.ranking != nil {
		ranking := make(map[string]any)
		if config.ranking.Ranker != "" {
			ranking["ranker"] = config.ranking.Ranker
		}
		if config.ranking.ScoreThreshold > 0 {
			ranking["score_threshold"] = config.ranking.ScoreThreshold
		}
		options["ranking_options"] = ranking
	}
	if config.filters != nil {
		options["filters"] = serializeFileSearchFilter(config.filters)
	}
	return providerTool("file_search", "file_search", options)
}

func serializeFileSearchFilter(filter FileSearchFilter) any {
	switch typed := filter.(type) {
	case *FileSearchComparisonFilter:
		return map[string]any{
			"key":                     typed.Key,
			providerToolOptionTypeKey: typed.Type,
			"value":                   typed.Value,
		}
	case *FileSearchCompoundFilter:
		filters := make([]any, len(typed.Filters))
		for index, nested := range typed.Filters {
			filters[index] = serializeFileSearchFilter(nested)
		}
		return map[string]any{
			providerToolOptionTypeKey: typed.Type,
			"filters":                 filters,
		}
	default:
		return nil
	}
}

// ImageGenerationOption configures OpenAI image generation as a Responses tool.
type ImageGenerationOption func(*imageGenerationConfig)

type imageGenerationConfig struct {
	background        string
	inputFidelity     string
	inputImageMask    *ImageGenerationMask
	model             string
	moderation        string
	outputCompression *int
	outputFormat      string
	partialImages     *int
	quality           string
	size              string
}

// ImageGenerationMask identifies an inpainting mask by uploaded file ID or
// image URL. Empty fields are omitted.
type ImageGenerationMask struct {
	FileID   string
	ImageURL string
}

// WithBackground sets the background, such as "transparent", "opaque", or
// "auto".
func WithBackground(background string) ImageGenerationOption {
	return func(config *imageGenerationConfig) { config.background = background }
}

// WithInputFidelity sets how closely edits preserve the input images, "low"
// or "high".
func WithInputFidelity(fidelity string) ImageGenerationOption {
	return func(config *imageGenerationConfig) { config.inputFidelity = fidelity }
}

// WithInputImageMask sets the mask for inpainting edits.
func WithInputImageMask(mask ImageGenerationMask) ImageGenerationOption {
	return func(config *imageGenerationConfig) { config.inputImageMask = &mask }
}

// WithImageModel sets the image model the tool uses, such as "gpt-image-2".
func WithImageModel(model string) ImageGenerationOption {
	return func(config *imageGenerationConfig) { config.model = model }
}

// WithModeration sets the moderation level, "auto" or "low".
func WithModeration(moderation string) ImageGenerationOption {
	return func(config *imageGenerationConfig) { config.moderation = moderation }
}

// WithOutputCompression sets the compression level, 0 to 100, for JPEG and
// WebP output.
func WithOutputCompression(compression int) ImageGenerationOption {
	return func(config *imageGenerationConfig) { config.outputCompression = &compression }
}

// WithOutputFormat sets the output format, such as "png", "jpeg", or "webp".
func WithOutputFormat(format string) ImageGenerationOption {
	return func(config *imageGenerationConfig) { config.outputFormat = format }
}

// WithPartialImages sets how many partial images to stream before the final
// image, 0 to 3.
func WithPartialImages(images int) ImageGenerationOption {
	return func(config *imageGenerationConfig) { config.partialImages = &images }
}

// WithImageQuality sets the rendering quality, such as "low", "medium",
// "high", or "auto".
func WithImageQuality(quality string) ImageGenerationOption {
	return func(config *imageGenerationConfig) { config.quality = quality }
}

// WithImageSize sets the image size, such as "1024x1024" or "auto".
func WithImageSize(size string) ImageGenerationOption {
	return func(config *imageGenerationConfig) { config.size = size }
}

func imageGenerationTool(opts ...ImageGenerationOption) sigma.Tool {
	config := imageGenerationConfig{}
	for _, opt := range opts {
		opt(&config)
	}
	options := make(map[string]any)
	if config.background != "" {
		options["background"] = config.background
	}
	if config.inputFidelity != "" {
		options["input_fidelity"] = config.inputFidelity
	}
	if config.inputImageMask != nil {
		mask := make(map[string]any)
		if config.inputImageMask.FileID != "" {
			mask["file_id"] = config.inputImageMask.FileID
		}
		if config.inputImageMask.ImageURL != "" {
			mask["image_url"] = config.inputImageMask.ImageURL
		}
		options["input_image_mask"] = mask
	}
	if config.model != "" {
		options["model"] = config.model
	}
	if config.moderation != "" {
		options["moderation"] = config.moderation
	}
	if config.outputCompression != nil {
		options["output_compression"] = *config.outputCompression
	}
	if config.outputFormat != "" {
		options["output_format"] = config.outputFormat
	}
	if config.partialImages != nil {
		options["partial_images"] = *config.partialImages
	}
	if config.quality != "" {
		options["quality"] = config.quality
	}
	if config.size != "" {
		options["size"] = config.size
	}
	return providerTool("image_generation", "image_generation", options)
}

func providerTool(name string, providerType string, options map[string]any) sigma.Tool {
	if len(options) == 0 {
		options = nil
	}
	return sigma.Tool{
		Name:                   name,
		ProviderDefinedType:    providerType,
		ProviderDefinedOptions: options,
	}
}

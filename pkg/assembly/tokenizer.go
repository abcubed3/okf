package assembly

import (
	"fmt"
	"strings"
	"sync"

	"github.com/tiktoken-go/tokenizer"
)

const (
	// EncodingO200kBase is the OpenAI o200k_base BPE encoding (GPT-4o, o1, o3, GPT-4.1, GPT-5).
	EncodingO200kBase = "o200k_base"
	// EncodingCl100kBase is the OpenAI cl100k_base BPE encoding (GPT-4, GPT-3.5-turbo).
	EncodingCl100kBase = "cl100k_base"
	// EncodingHeuristic estimates tokens as UTF-8 byte length divided by four.
	EncodingHeuristic = "heuristic"
	// DefaultTokenEncoding is the default tokenizer encoding used when none is specified.
	DefaultTokenEncoding = EncodingO200kBase
)

// TokenCounter counts tokens in text using a specific tokenizer encoding.
type TokenCounter interface {
	// Count returns the number of tokens in text.
	Count(text string) (int, error)
	// Encoding returns the canonical name of the tokenizer encoding.
	Encoding() string
}

// HeuristicTokenCounter estimates token counts by dividing UTF-8 byte length by 4.
type HeuristicTokenCounter struct{}

// NewHeuristicTokenCounter returns a fast, allocation-free heuristic TokenCounter.
func NewHeuristicTokenCounter() TokenCounter {
	return HeuristicTokenCounter{}
}

// Count estimates tokens as len(text) / 4.
func (HeuristicTokenCounter) Count(text string) (int, error) {
	return len(text) / 4, nil
}

// Encoding returns "heuristic".
func (HeuristicTokenCounter) Encoding() string {
	return EncodingHeuristic
}

type bpeTokenCounter struct {
	encoding string
	codec    tokenizer.Codec

	xmlWrapperOnce   sync.Once
	xmlWrapperTokens int
	xmlWrapperErr    error
}

func (b *bpeTokenCounter) Count(text string) (int, error) {
	if text == "" {
		return 0, nil
	}
	return b.codec.Count(text)
}

func (b *bpeTokenCounter) Encoding() string {
	return b.encoding
}

func (b *bpeTokenCounter) cachedXMLWrapperTokens() (int, error) {
	b.xmlWrapperOnce.Do(func() {
		openToks, err := b.codec.Count(xmlOpenWrapper)
		if err != nil {
			b.xmlWrapperErr = err
			return
		}
		closeToks, err := b.codec.Count(xmlCloseWrapper)
		if err != nil {
			b.xmlWrapperErr = err
			return
		}
		b.xmlWrapperTokens = openToks + closeToks
	})
	return b.xmlWrapperTokens, b.xmlWrapperErr
}

type encoderEntry struct {
	once    sync.Once
	counter *bpeTokenCounter
	err     error
}

type encoderRegistry struct {
	mu      sync.RWMutex
	entries map[string]*encoderEntry
}

var defaultEncoderRegistry = &encoderRegistry{
	entries: make(map[string]*encoderEntry),
}

func (r *encoderRegistry) getBPE(encoding string, tokEnc tokenizer.Encoding) (*bpeTokenCounter, error) {
	r.mu.RLock()
	entry, ok := r.entries[encoding]
	r.mu.RUnlock()

	if !ok {
		r.mu.Lock()
		entry, ok = r.entries[encoding]
		if !ok {
			entry = &encoderEntry{}
			r.entries[encoding] = entry
		}
		r.mu.Unlock()
	}

	entry.once.Do(func() {
		codec, err := tokenizer.Get(tokEnc)
		if err != nil {
			entry.err = fmt.Errorf("failed to initialize %q tokenizer: %w", encoding, err)
			return
		}
		entry.counter = &bpeTokenCounter{
			encoding: encoding,
			codec:    codec,
		}
	})

	if entry.err != nil {
		return nil, entry.err
	}
	return entry.counter, nil
}

// NewTokenCounter returns a built-in TokenCounter for the given encoding name.
// Supported values are "o200k_base" (default when empty), "cl100k_base", and "heuristic".
// BPE encoders are initialized lazily and cached in a concurrency-safe registry.
func NewTokenCounter(encoding string) (TokenCounter, error) {
	norm := strings.ToLower(strings.TrimSpace(encoding))
	if norm == "" {
		norm = DefaultTokenEncoding
	}

	switch norm {
	case EncodingO200kBase:
		return defaultEncoderRegistry.getBPE(EncodingO200kBase, tokenizer.O200kBase)
	case EncodingCl100kBase:
		return defaultEncoderRegistry.getBPE(EncodingCl100kBase, tokenizer.Cl100kBase)
	case EncodingHeuristic:
		return HeuristicTokenCounter{}, nil
	default:
		return nil, fmt.Errorf("unsupported token encoding %q: supported encodings are %q, %q, and %q",
			encoding, EncodingO200kBase, EncodingCl100kBase, EncodingHeuristic)
	}
}

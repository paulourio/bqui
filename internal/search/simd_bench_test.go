package search

import (
	"strings"
	"testing"
)

func BenchmarkSIMDKernels(b *testing.B) {
	// 64 KiB ASCII text (typical catalog/SQL chunk) with frequent 's' / 'e' letters.
	asciiLine := "customer_order_id  STRING  Standard order identifier for sales analytics pipeline\n"
	ascii64K := strings.Repeat(asciiLine, (64<<10)/len(asciiLine))
	b.Run("IndexNonASCII/64KB", func(b *testing.B) {
		b.Run("SIMD", func(b *testing.B) {
			b.SetBytes(int64(len(ascii64K)))
			for b.Loop() {
				if IndexNonASCII(ascii64K) != -1 {
					b.Fatal("unexpected hit")
				}
			}
		})
		b.Run("ScalarSWAR", func(b *testing.B) {
			b.SetBytes(int64(len(ascii64K)))
			for b.Loop() {
				if indexNonASCIIScalar(ascii64K) != -1 {
					b.Fatal("unexpected hit")
				}
			}
		})
	})

	b.Run("IndexAnchor/64KB_absent_stopASCII", func(b *testing.B) {
		b.Run("SIMD", func(b *testing.B) {
			b.SetBytes(int64(len(ascii64K)))
			for b.Loop() {
				if IndexAnchor(ascii64K, 'z', false, false) != -1 {
					b.Fatal("unexpected hit")
				}
			}
		})
		b.Run("ScalarSWAR", func(b *testing.B) {
			b.SetBytes(int64(len(ascii64K)))
			for b.Loop() {
				if indexAnchorScalar(ascii64K, 'z', 0x20, 0x00) != -1 {
					b.Fatal("unexpected hit")
				}
			}
		})
	})

	b.Run("IndexAnchor/64KB_absent_stopNonASCII", func(b *testing.B) {
		b.Run("SIMD", func(b *testing.B) {
			b.SetBytes(int64(len(ascii64K)))
			for b.Loop() {
				if IndexAnchor(ascii64K, 'z', false, true) != -1 {
					b.Fatal("unexpected hit")
				}
			}
		})
		b.Run("ScalarSWAR", func(b *testing.B) {
			b.SetBytes(int64(len(ascii64K)))
			for b.Loop() {
				if indexAnchorScalar(ascii64K, 'z', 0x20, 0x80) != -1 {
					b.Fatal("unexpected hit")
				}
			}
		})
	})

	// Adversarial false-positive first-byte: 's' appears ~4x per line, 'z' never.
	b.Run("IndexAnchorPair/64KB_common_first_stopNonASCII", func(b *testing.B) {
		b.Run("SIMD", func(b *testing.B) {
			b.SetBytes(int64(len(ascii64K)))
			for b.Loop() {
				if IndexAnchorPair(ascii64K, 's', false, 'z', false, 7, true) != -1 {
					b.Fatal("unexpected hit")
				}
			}
		})
		b.Run("ScalarSWAR", func(b *testing.B) {
			b.SetBytes(int64(len(ascii64K)))
			for b.Loop() {
				if indexAnchorPairScalar(ascii64K, 's', 0x20, 'z', 0x20, 0x80, 7) != -1 {
					b.Fatal("unexpected hit")
				}
			}
		})
	})

	// Typical Portuguese table description (mixed ASCII + accents).
	ptText := strings.Repeat("valor_liquido  NUMERIC  Valor líquido após dedução de impostos em São Paulo (não cancelado)\n", 100)
	b.Run("Fold/Portuguese_9KB", func(b *testing.B) {
		b.SetBytes(int64(len(ptText)))
		for b.Loop() {
			if len(Fold(ptText)) == 0 {
				b.Fatal("empty")
			}
		}
	})
}

package cms

import (
	"bytes"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBERToDER_ZeroCopyFastPathForCanonicalDER(t *testing.T) {
	// Canonical definite-length DER: SEQUENCE { OCTET STRING (200 bytes) }
	payload := bytes.Repeat([]byte{0xAB}, 200)
	inner := make([]byte, 0, 3+len(payload))
	inner = append(inner, 0x04, 0x81, byte(len(payload)))
	inner = append(inner, payload...)

	der := make([]byte, 0, 3+len(inner))
	der = append(der, 0x30, 0x81, byte(len(inner)))
	der = append(der, inner...)

	out, err := berToDER(der)
	require.NoError(t, err)
	assert.Equal(t, der, out)
	// Must return the exact original slice without copying.
	assert.Same(t, &der[0], &out[0])

	allocs := testing.AllocsPerRun(50, func() {
		got, err := berToDER(der)
		if err != nil || len(got) != len(der) {
			t.Fatalf("unexpected result: len=%d err=%v", len(got), err)
		}
	})
	assert.Zero(t, allocs, "canonical DER fast path must perform zero allocations")
}

func TestBERToDER_IndefiniteAndNonCanonicalNormalization(t *testing.T) {
	t.Parallel()

	// Indefinite SEQUENCE containing:
	//   - non-canonical definite OCTET STRING (0x81 0x03 "abc")
	//   - indefinite constructed OCTET STRING { primitive "de", primitive "fg" }
	ber := []byte{
		0x30, 0x80,
		0x04, 0x81, 0x03, 'a', 'b', 'c',
		0x24, 0x80,
		0x04, 0x02, 'd', 'e',
		0x04, 0x02, 'f', 'g',
		0x00, 0x00,
		0x00, 0x00,
	}
	wantDER := []byte{
		0x30, 0x0f,
		0x04, 0x03, 'a', 'b', 'c',
		0x24, 0x08,
		0x04, 0x02, 'd', 'e',
		0x04, 0x02, 'f', 'g',
	}

	got, err := berToDER(ber)
	require.NoError(t, err)
	assert.Equal(t, wantDER, got)

	// Re-running on the normalized DER takes the zero-copy fast path.
	got2, err := berToDER(got)
	require.NoError(t, err)
	assert.Same(t, &got[0], &got2[0])
}

func TestBERToDER_DeepNestingNoMemoryAmplification(t *testing.T) {
	// Wrap a 64 KiB payload in 40 nested indefinite-length SEQUENCEs.
	const depth = 40
	const payloadSize = 64 * 1024

	payload := bytes.Repeat([]byte{0x42}, payloadSize)
	var buf bytes.Buffer
	for range depth {
		buf.Write([]byte{0x30, 0x80})
	}
	buf.Write([]byte{0x04, 0x83, byte((payloadSize >> 16) & 0xff), byte((payloadSize >> 8) & 0xff), byte(payloadSize & 0xff)})
	buf.Write(payload)
	for range depth {
		buf.Write([]byte{0x00, 0x00})
	}
	ber := buf.Bytes()

	got, err := berToDER(ber)
	require.NoError(t, err)
	require.Greater(t, len(got), payloadSize)

	// Measure total bytes allocated by berToDER on deeply nested BER:
	// with O(depth * size) copying this would allocate > 40 * 64 KiB = 2.5 MiB;
	// with single-buffer normalization it must stay well under 3 * payloadSize.
	res := testing.Benchmark(func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			out, err := berToDER(ber)
			if err != nil || len(out) == 0 {
				b.Fatalf("berToDER failed: %v", err)
			}
		}
	})
	assert.Less(t, res.AllocedBytesPerOp(), int64(3*payloadSize),
		"BER normalization must not amplify memory O(depth * size)")
}

func TestBERToDER_RejectsInvalidInputs(t *testing.T) {
	t.Parallel()

	// Exceeding maxBERDepth (64)
	var deep bytes.Buffer
	for range maxBERDepth + 2 {
		deep.Write([]byte{0x30, 0x80})
	}
	deep.Write([]byte{0x05, 0x00})
	for range maxBERDepth + 2 {
		deep.Write([]byte{0x00, 0x00})
	}

	tests := []struct {
		name string
		in   []byte
	}{
		{name: "empty", in: nil},
		{name: "trailing_bytes_der", in: []byte{0x04, 0x01, 'a', 0xff}},
		{name: "trailing_bytes_ber", in: []byte{0x30, 0x80, 0x04, 0x01, 'a', 0x00, 0x00, 0xff}},
		{name: "primitive_indefinite", in: []byte{0x04, 0x80, 'a', 0x00, 0x00}},
		{name: "unterminated_indefinite", in: []byte{0x30, 0x80, 0x04, 0x01, 'a'}},
		{name: "length_exceeds_bounds", in: []byte{0x04, 0x10, 'a', 'b'}},
		{name: "depth_exceeded", in: deep.Bytes()},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, err := berToDER(tc.in)
			require.Error(t, err)
		})
	}
}

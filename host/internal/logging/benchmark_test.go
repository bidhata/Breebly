package logging

import (
	"io"
	"testing"
)

func BenchmarkLogThroughput(b *testing.B) {
	for _, tc := range []struct{ name, message string }{
		{"plain", "Finished processing the selected job"},
		{"query", "Fetching https://cdn.example.test/video?quality=best&access_token=fixture"},
		{"mixed", "Authorization: Bearer fixture\n{\"session_id\":\"fixture\"}\n.test\tTRUE\t/\tFALSE\t0\tname\tfixture"},
	} {
		b.Run("redact/"+tc.name, func(b *testing.B) {
			b.SetBytes(int64(len(tc.message)))
			b.ReportAllocs()
			for b.Loop() {
				RedactString(tc.message)
			}
		})
		b.Run("logger/"+tc.name, func(b *testing.B) {
			logger := NewLogger(io.Discard, LevelInfo)
			b.SetBytes(int64(len(tc.message)))
			b.ReportAllocs()
			for b.Loop() {
				logger.Info("jobs", "%s", tc.message)
			}
		})
	}
}

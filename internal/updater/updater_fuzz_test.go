package updater

import "testing"

func FuzzCompareVersions(f *testing.F) {
	f.Add("0.22.0", "0.23.0")
	f.Add("v0.23.0-beta", "0.23.0")
	f.Add("", "1.0.0")
	f.Fuzz(func(t *testing.T, a, b string) {
		_, _ = CompareVersions(a, b)
	})
}

func FuzzParseChecksumForAsset(f *testing.F) {
	f.Add("aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa  kula-0.23.0-amd64.tar.gz\n", "kula-0.23.0-amd64.tar.gz")
	f.Add("bad  file\n", "file")
	f.Fuzz(func(t *testing.T, text, asset string) {
		_, _ = ParseChecksumForAsset(text, asset)
	})
}

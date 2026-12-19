package agekey

import "testing"

func BenchmarkFromSSHPublicKey(b *testing.B) {
	key := []byte(sshToAgeVectors[0].ssh)
	b.ReportAllocs()
	for range b.N {
		if _, err := FromSSHPublicKey(key); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkParseRecipient(b *testing.B) {
	for _, bc := range []struct {
		name string
		in   string
	}{
		{"age", sshToAgeVectors[0].age},
		{"postQuantum", postQuantum},
		{"ssh", sshToAgeVectors[0].ssh},
	} {
		b.Run(bc.name, func(b *testing.B) {
			b.ReportAllocs()
			for range b.N {
				if _, err := ParseRecipient(bc.in); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

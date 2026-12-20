package configfile

import "testing"

type benchCfg struct {
	Name  string   `json:"name"`
	Host  string   `json:"host"`
	Port  int      `json:"port"`
	Items []string `json:"items"`
	extra Extra
}

func BenchmarkDecodeEncode(b *testing.B) {
	data := []byte(`{"name":"hk","host":"192.0.2.10","port":22,"items":["a","b","c"],"futureField":{"x":1},"another":true}`)
	b.ReportAllocs()
	for b.Loop() {
		var c benchCfg
		extra, err := Decode(data, &c)
		if err != nil {
			b.Fatal(err)
		}
		if _, err := Encode(&c, extra); err != nil {
			b.Fatal(err)
		}
	}
}

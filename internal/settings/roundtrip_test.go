package settings

import (
	"encoding/json"
	"reflect"
	"testing"
)

// 每字段填非默认值再 Marshal→Unmarshal 逐字段比对：
// 新增字段漏了 MarshalJSON 影子结构体/赋值会静默不落盘，这里立刻红。
// 填充规则：标量取与默认不同的值（bool 取反、数加偏移、字符串加后缀），
// slice/map/指针/嵌套结构体特判（见 setNonDefault）。
func TestSettingsRoundTripEveryField(t *testing.T) {
	want := Default()
	v := reflect.ValueOf(&want).Elem()
	for i := 0; i < v.NumField(); i++ {
		if v.Type().Field(i).PkgPath != "" {
			continue // extra 等未导出字段不参与
		}
		setNonDefault(t, v.Field(i))
	}
	data, err := json.Marshal(want)
	if err != nil {
		t.Fatal(err)
	}
	got := Default() // 与 Load 一致：默认打底再覆盖文件里写了的字段
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	wv, gv := reflect.ValueOf(want), reflect.ValueOf(got)
	for i := 0; i < wv.NumField(); i++ {
		f := wv.Type().Field(i)
		if f.PkgPath != "" {
			continue
		}
		if !reflect.DeepEqual(wv.Field(i).Interface(), gv.Field(i).Interface()) {
			t.Errorf("字段 %s 往返不一致：写入 %#v，读回 %#v（JSON %s）",
				f.Name, wv.Field(i).Interface(), gv.Field(i).Interface(), data)
		}
	}
}

// setNonDefault 把字段改成与当前（默认）值不同的值，嵌套结构体逐字段递归。
func setNonDefault(t *testing.T, f reflect.Value) {
	t.Helper()
	switch f.Kind() {
	case reflect.Bool:
		f.SetBool(!f.Bool())
	case reflect.Int, reflect.Int64:
		f.SetInt(f.Int() + 7)
	case reflect.Float32, reflect.Float64:
		f.SetFloat(f.Float() + 1.5)
	case reflect.String:
		f.SetString(f.String() + "-x")
	case reflect.Slice: // RecentConnections
		f.Set(reflect.ValueOf([]string{"c-a", "c-b"}))
	case reflect.Map: // FileColumnWidths
		f.Set(reflect.ValueOf(map[string]float32{"name": 123}))
	case reflect.Pointer: // CloseConnWindow：默认 nil，填指向 false 的指针
		p := reflect.New(f.Type().Elem())
		setNonDefault(t, p.Elem())
		f.Set(p)
	case reflect.Struct: // Window
		for i := 0; i < f.NumField(); i++ {
			if f.Type().Field(i).PkgPath != "" {
				continue
			}
			setNonDefault(t, f.Field(i))
		}
	default:
		t.Fatalf("字段类型 %s 没写非默认填充规则，补上再测", f.Type())
	}
}

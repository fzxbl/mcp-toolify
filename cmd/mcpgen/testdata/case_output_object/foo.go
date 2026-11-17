package case_output_object

import (
	"encoding/json"
	"time"
)

type Thing struct {
	Name string `json:"name"`
	N    int    `json:"n"`
}

type Things []Thing

// Custom 底层是 struct，但自定义了 JSON 编码（编码成字符串），不能当 object 直出。
type Custom struct{ V string }

func (c Custom) MarshalJSON() ([]byte, error) { return json.Marshal(c.V) }

// CustomPtr 只在指针接收者上自定义编码：*T 的方法集包含它，同样不能当 object 直出。
type CustomPtr struct{ V string }

func (c *CustomPtr) MarshalJSON() ([]byte, error) { return json.Marshal(c.V) }

// Obj struct 值：直出。
//
// mcp:tool
func Obj(name string) (Thing, error) { return Thing{Name: name, N: 1}, nil }

// ObjNoErr 单个非 error 返回的 struct 值：直出。
//
// mcp:tool
func ObjNoErr(name string) Thing { return Thing{Name: name} }

// Ptr 指向 struct 的指针：直出，nil 归一为零值。
//
// mcp:tool
func Ptr(name string) (*Thing, error) {
	if name == "" {
		return nil, nil
	}
	return &Thing{Name: name, N: 2}, nil
}

// Map map：直出，nil 归一为空对象。
//
// mcp:tool
func Map(name string) (map[string]int, error) {
	if name == "" {
		return nil, nil
	}
	return map[string]int{name: 3}, nil
}

// List 切片：包 result。
//
// mcp:tool
func List() ([]Thing, error) { return []Thing{{Name: "a"}}, nil }

// Named 命名切片类型：包 result。
//
// mcp:tool
func Named() (Things, error) { return Things{{Name: "b"}}, nil }

// When time.Time 底层是 struct 但编码成字符串：包 result。
//
// mcp:tool
func When() (time.Time, error) { return time.Unix(0, 0).UTC(), nil }

// Cust 自定义 MarshalJSON 的 struct：包 result。
//
// mcp:tool
func Cust() (Custom, error) { return Custom{V: "c"}, nil }

// CustPtr 指针接收者自定义编码的 struct：包 result。
//
// mcp:tool
func CustPtr() (CustomPtr, error) { return CustomPtr{V: "d"}, nil }

// Any 静态类型未知：包 result。
//
// mcp:tool
func Any() (any, error) { return map[string]int{"x": 1}, nil }

// Text mcp:output=text 优先：struct 也输出纯文本。
//
// mcp:tool
// mcp:output=text
func Text(name string) (Thing, error) { return Thing{Name: name}, nil }

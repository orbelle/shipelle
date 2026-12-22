package azfake

import (
	"net/http"
	"testing"
)

func TestDelete(t *testing.T) {
	s := New(t)
	s.ARM["/x"] = `{"name":"x"}`
	del := func() int {
		req, _ := http.NewRequest(http.MethodDelete, s.URL+"/x", nil)
		resp, err := s.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	if code := del(); code != http.StatusOK {
		t.Fatalf("delete: %d", code)
	}
	if _, ok := s.ARM["/x"]; ok {
		t.Fatal("the deleted path is still stored")
	}
	if code := del(); code != http.StatusNotFound {
		t.Fatalf("second delete: %d", code)
	}
	resp, err := s.Client().Get(s.URL + "/x")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("get after delete: %d", resp.StatusCode)
	}
}

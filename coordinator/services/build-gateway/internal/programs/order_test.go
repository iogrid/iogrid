package programs

import (
	"encoding/json"
	"errors"
	"os"
	"reflect"
	"strings"
	"testing"
)

func TestOrdersAreThoseOfTheContract(t *testing.T) {
	raw, err := os.ReadFile("../../../../../docs/contracts/programs-v1/vectors.json")
	if err != nil {
		t.Fatal(err)
	}
	var v struct {
		Orders []struct {
			Order, Complete Order
			Size            int
		}
		Wrong []struct {
			Order Order
			Field string
		} `json:"wrong_orders"`
	}
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	if len(v.Orders) == 0 || len(v.Wrong) == 0 {
		t.Fatal("the vectors have no orders")
	}
	for _, c := range v.Orders {
		got := c.Order
		if err := got.Complete(); err != nil {
			t.Errorf("%s: %v", c.Order.Image, err)
		}
		if !reflect.DeepEqual(got, c.Complete) {
			t.Errorf("complete is\n%+v, want\n%+v", got, c.Complete)
		}
		if got.Size() != c.Size {
			t.Errorf("%s has the size %d, want %d", got.Image, got.Size(), c.Size)
		}
	}
	for _, c := range v.Wrong {
		var fault *Fault
		if err := c.Order.Complete(); !errors.As(err, &fault) || fault.Field != c.Field {
			t.Errorf("%+v: %v, want a fault of %s", c.Order, err, c.Field)
		}
	}
}

func TestAFaultHasNoValueOfASetting(t *testing.T) {
	o := Order{Image: "busybox", Stays: true, Settings: map[string]string{"KEY": "very-secret\x00"}}
	if err := o.Complete(); err == nil || strings.Contains(err.Error(), "very-secret") {
		t.Fatal(err)
	}
}

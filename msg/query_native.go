package msg

import (
	"fmt"
	"reflect"
)

const nativeQueryResultSlots = 50

// MarshalC encodes the fixed-size native GenQueryOut_PI result array.
func (q QueryResponse) MarshalC(enc *encoder) error {
	if q.AttributeCount < 0 || q.AttributeCount > nativeQueryResultSlots || len(q.SQLResult) != q.AttributeCount {
		return fmt.Errorf("%w: query attributes=%d results=%d", ErrInvalidSliceLength, q.AttributeCount, len(q.SQLResult))
	}

	v := reflect.ValueOf(q)
	for i := 1; i < 5; i++ {
		if err := enc.encode(v.Field(i)); err != nil {
			return err
		}
	}

	for i := 0; i < nativeQueryResultSlots; i++ {
		var result SQLResult
		if i < q.AttributeCount {
			result = q.SQLResult[i]
		}
		if err := enc.encode(reflect.ValueOf(result)); err != nil {
			return err
		}
	}
	return nil
}

// UnmarshalC consumes all native result slots, retaining only active columns.
func (q *QueryResponse) UnmarshalC(d *decoder) error {
	v := reflect.ValueOf(q).Elem()
	for i := 1; i < 5; i++ {
		if err := d.decode(v.Field(i)); err != nil {
			return err
		}
	}
	if q.AttributeCount < 0 || q.AttributeCount > nativeQueryResultSlots {
		return fmt.Errorf("%w: query attributes=%d", ErrInvalidSliceLength, q.AttributeCount)
	}

	q.SQLResult = make([]SQLResult, q.AttributeCount)
	depth := len(d.scopes)
	d.scopes = append(d.scopes, scope{val: v, field: 5})
	defer func() { d.scopes = d.scopes[:depth] }()

	for i := 0; i < nativeQueryResultSlots; i++ {
		if i < q.AttributeCount {
			if err := d.decode(reflect.ValueOf(&q.SQLResult[i]).Elem()); err != nil {
				return err
			}
		} else {
			var unused SQLResult
			if err := d.decode(reflect.ValueOf(&unused).Elem()); err != nil {
				return err
			}
		}
	}
	return nil
}

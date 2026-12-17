package api

import (
	"errors"
	"fmt"
	"os"
	"reflect"
	"testing"

	"github.com/kuleuven/iron/msg"
)

func TestError(t *testing.T) {
	testErr := &msg.IRODSError{
		Code: -2001,
	}

	assert := func(err error) {
		code, ok := ErrorCode(err)
		if !ok {
			t.Errorf("expected *msg.IRODSError, got %s", reflect.TypeOf(err))
		} else if code != testErr.Code {
			t.Errorf("expected %d, got %d", testErr.Code, code)
		}
	}

	assert(testErr)
	assert(fmt.Errorf("%w: test", testErr))
	assert(errors.Join(fmt.Errorf("%w: wrap", testErr), os.ErrInvalid))
	assert(errors.Join(os.ErrInvalid, fmt.Errorf("%w: reverse wrap", testErr)))

	if !Is(testErr, -2001) {
		t.Error("Is(err, -2001) is false")
	}

	if !Is(testErr, -2000) {
		t.Error("Is(err, -2000) is false")
	}

	if Is(testErr, -3000) {
		t.Error("Is(err, -3000) is true")
	}
}

func TestIsRounding(t *testing.T) {
	for _, tc := range []struct {
		err  error
		code msg.ErrorCode
		want bool
	}{
		{&msg.IRODSError{Code: -2005}, -2000, true},
		{&msg.IRODSError{Code: -2999}, -2000, true},
		{&msg.IRODSError{Code: -3001}, -2000, false},
		{&msg.IRODSError{Code: -1999}, -2000, false},
		{&msg.IRODSError{Code: -2005}, -2005, true},
		{&msg.IRODSError{Code: -500}, 0, false},
		{&msg.IRODSError{Code: 500}, 0, false},
		{&msg.IRODSError{Code: 0}, 0, true},
		{&msg.IRODSError{Code: -500}, -1000, false},
		{&msg.IRODSError{Code: -2001}, -2001, true},
		{os.ErrInvalid, -2000, false},
		{nil, 0, false},
	} {
		if got := Is(tc.err, tc.code); got != tc.want {
			t.Errorf("Is(%v, %d) = %t, want %t", tc.err, tc.code, got, tc.want)
		}
	}
}

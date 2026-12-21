package custody

import (
	"reflect"
	"testing"
)

func TestCloudTierSigningOutsidePublicScope(t *testing.T) {
	for _, typ := range []reflect.Type{reflect.TypeOf((*Backend)(nil)).Elem(), reflect.TypeOf((*Service)(nil)), reflect.TypeOf((*SocketClient)(nil))} {
		if _, ok := typ.MethodByName("SignOwnershipProof"); ok {
			t.Errorf("%v still offers commercial tier signing", typ)
		}
	}
}

// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: Copyright 2026 Sony Group Corporation

package types_test

import (
	"bytes"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/sony/niwashi/internal/types"
	"gopkg.in/yaml.v3"
)

func TestImport_Validate(t *testing.T) {
	tests := []struct {
		name    string
		imp     *types.Import
		wantErr bool
	}{
		{name: "from is set", imp: &types.Import{From: "proxy_ca_cert"}},
		{name: "optional with from", imp: &types.Import{From: "proxy_ca_cert", Optional: true}},
		{name: "empty from", imp: &types.Import{}, wantErr: true},
		{name: "optional without from", imp: &types.Import{Optional: true}, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.imp.Validate()
			if (err != nil) != tt.wantErr {
				t.Errorf("Validate() error = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}

func TestImports_Validate(t *testing.T) {
	tests := []struct {
		name    string
		imports types.Imports
		wantErr string // empty means no error
	}{
		{
			name:    "all valid",
			imports: types.Imports{"cert": {From: "proxy_ca_cert"}, "endpoint": {From: "proxy_endpoint", Optional: true}},
		},
		{
			name:    "one has an empty from",
			imports: types.Imports{"cert": {From: "proxy_ca_cert"}, "endpoint": {}},
			wantErr: `import "endpoint"`,
		},
		{
			// a YAML null value, e.g. "cert:" with nothing after it
			name:    "nil entry",
			imports: types.Imports{"cert": nil},
			wantErr: `import "cert"`,
		},
		{name: "empty", imports: types.Imports{}},
		{name: "nil", imports: nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.imports.Validate()
			if tt.wantErr == "" {
				if err != nil {
					t.Fatalf("Validate() error = %v", err)
				}
				return
			}
			if err == nil {
				t.Fatal("Validate() succeeded unexpectedly")
			}
			if !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("Validate() error = %v, want %q in it", err, tt.wantErr)
			}
		})
	}
}

func TestImports_Merge(t *testing.T) {
	tests := []struct {
		name  string
		base  types.Imports
		other types.Imports
		want  types.Imports
	}{
		{
			// the later definition replaces the earlier one as a whole (029 3-3)
			name:  "same param",
			base:  types.Imports{"cert": {From: "old"}},
			other: types.Imports{"cert": {From: "new", Optional: true}},
			want:  types.Imports{"cert": {From: "new", Optional: true}},
		},
		{
			// optional is not kept from the earlier definition
			name:  "later definition without optional",
			base:  types.Imports{"cert": {From: "old", Optional: true}},
			other: types.Imports{"cert": {From: "new"}},
			want:  types.Imports{"cert": {From: "new"}},
		},
		{
			name:  "different params",
			base:  types.Imports{"cert": {From: "proxy_ca_cert"}},
			other: types.Imports{"endpoint": {From: "proxy_endpoint"}},
			want:  types.Imports{"cert": {From: "proxy_ca_cert"}, "endpoint": {From: "proxy_endpoint"}},
		},
		{
			name:  "nil base",
			base:  nil,
			other: types.Imports{"cert": {From: "new"}},
			want:  types.Imports{"cert": {From: "new"}},
		},
		{
			name:  "nil other",
			base:  types.Imports{"cert": {From: "old"}},
			other: nil,
			want:  types.Imports{"cert": {From: "old"}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := tt.base.Merge(tt.other)
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("Merge() = %v, want %v", got, tt.want)
			}
		})
	}

	t.Run("does not share entries with the inputs", func(t *testing.T) {
		base := types.Imports{"cert": {From: "old"}}
		other := types.Imports{"endpoint": {From: "proxy_endpoint"}}
		got := base.Merge(other)
		got["cert"].From = "changed"
		got["endpoint"].From = "changed"
		if base["cert"].From != "old" || other["endpoint"].From != "proxy_endpoint" {
			t.Errorf("Merge() result shares entries with the inputs: base=%v other=%v", base, other)
		}
	})
}

// decodeImports decodes src as the loader does, with unknown fields rejected.
func decodeImports(src string) (types.Imports, error) {
	var v struct {
		Import types.Imports `yaml:"import"`
	}
	d := yaml.NewDecoder(bytes.NewBufferString(src))
	d.KnownFields(true)
	err := d.Decode(&v)
	return v.Import, err
}

func TestImport_UnmarshalYAML(t *testing.T) {
	tests := []struct {
		name    string
		src     string
		want    types.Imports
		wantErr bool
	}{
		{
			name: "short form",
			src:  "import:\n  cert: proxy_ca_cert\n",
			want: types.Imports{"cert": {From: "proxy_ca_cert"}},
		},
		{
			name: "mapping",
			src:  "import:\n  cert: {from: proxy_ca_cert, optional: true}\n",
			want: types.Imports{"cert": {From: "proxy_ca_cert", Optional: true}},
		},
		{
			name: "short form and mapping",
			src:  "import:\n  cert: proxy_ca_cert\n  endpoint:\n    from: proxy_endpoint\n",
			want: types.Imports{"cert": {From: "proxy_ca_cert"}, "endpoint": {From: "proxy_endpoint"}},
		},
		{
			// node.Decode does not inherit KnownFields(true), so UnmarshalYAML checks the keys
			name:    "unknown field",
			src:     "import:\n  cert: {form: proxy_ca_cert}\n",
			wantErr: true,
		},
		{
			name:    "sequence",
			src:     "import:\n  cert: [a, b]\n",
			wantErr: true,
		},
		{
			name:    "optional is not a bool",
			src:     "import:\n  cert: {from: proxy_ca_cert, optional: maybe}\n",
			wantErr: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := decodeImports(tt.src)
			if (err != nil) != tt.wantErr {
				t.Fatalf("decode error = %v, wantErr %v", err, tt.wantErr)
			}
			if !tt.wantErr && !reflect.DeepEqual(got, tt.want) {
				t.Errorf("decoded = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestImports_Equal(t *testing.T) {
	tests := []struct {
		name string
		a, b types.Imports
		want bool
	}{
		{name: "both nil", want: true},
		{name: "nil and empty", a: nil, b: types.Imports{}, want: true},
		{
			name: "same mapping",
			a:    types.Imports{"cert": {From: "ca"}, "key": {From: "k", Optional: true}},
			b:    types.Imports{"cert": {From: "ca"}, "key": {From: "k", Optional: true}},
			want: true,
		},
		{name: "nil and non-empty", a: nil, b: types.Imports{"cert": {From: "ca"}}, want: false},
		{
			name: "different keys",
			a:    types.Imports{"cert": {From: "ca"}},
			b:    types.Imports{"ca": {From: "ca"}},
			want: false,
		},
		{
			name: "one more key",
			a:    types.Imports{"cert": {From: "ca"}},
			b:    types.Imports{"cert": {From: "ca"}, "key": {From: "k"}},
			want: false,
		},
		{
			name: "different from",
			a:    types.Imports{"cert": {From: "ca"}},
			b:    types.Imports{"cert": {From: "other"}},
			want: false,
		},
		{
			name: "different optional",
			a:    types.Imports{"cert": {From: "ca"}},
			b:    types.Imports{"cert": {From: "ca", Optional: true}},
			want: false,
		},
		{name: "both elements nil", a: types.Imports{"cert": nil}, b: types.Imports{"cert": nil}, want: true},
		{name: "one element nil", a: types.Imports{"cert": nil}, b: types.Imports{"cert": {From: "ca"}}, want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.a.Equal(tt.b); got != tt.want {
				t.Errorf("%v.Equal(%v) = %v, want %v", tt.a, tt.b, got, tt.want)
			}
			if got := tt.b.Equal(tt.a); got != tt.want {
				t.Errorf("%v.Equal(%v) = %v, want %v", tt.b, tt.a, got, tt.want)
			}
		})
	}
}

// The import recorded in state.json is the one in the plan, written and read
// back as JSON; it must still be equal to the one in the target.
func TestImports_Equal_JSONRoundTrip(t *testing.T) {
	imports := types.Imports{
		"cert": {From: "ca"},
		"key":  {From: "k", Optional: true},
	}
	b, err := json.Marshal(imports)
	if err != nil {
		t.Fatalf("json.Marshal() error = %v", err)
	}
	var got types.Imports
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatalf("json.Unmarshal() error = %v", err)
	}
	if !got.Equal(imports) {
		t.Errorf("%s read back as %v, want equal to %v", b, got, imports)
	}
}

// Copyright 2025 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package json

import (
	"bytes"
	jsonv1 "encoding/json"    //nolint:depguard // this package wraps it
	"encoding/json/jsontext"  //nolint:depguard // this package wraps it
	jsonv2 "encoding/json/v2" //nolint:depguard // this package wraps it
	"errors"
	"io"

	"gitea.dev/modules/util"
)

type JSONv2 struct {
	marshalOptions                  jsonv2.Options
	marshalRelaxedOptions           jsonv2.Options
	marshalKeepOptionalEmptyOptions jsonv2.Options
	unmarshalOptions                jsonv2.Options
	unmarshalCaseInsensitiveOptions jsonv2.Options
}

var jsonV2 JSONv2

func init() {
	commonMarshalOptions := []jsonv2.Options{
		jsonv2.FormatNilSliceAsNull(true),
		jsonv2.FormatNilMapAsNull(true),
	}
	jsonV2.marshalOptions = jsonv2.JoinOptions(commonMarshalOptions...)
	// when handling user's data, we want to allow invalid UTF-8 to be replaced with the replacement character, rather than returning an error.
	jsonV2.marshalRelaxedOptions = jsonv2.JoinOptions(append(commonMarshalOptions, jsontext.AllowInvalidUTF8(true))...)
	jsonV2.unmarshalOptions = jsonv2.DefaultOptionsV2()

	// By default, "json/v2" omitempty removes all `""` empty strings, no matter where it comes from.
	// v1 has a different behavior: if the `""` is from a null pointer, or a Marshal function, it is kept.
	// Golang issue: https://github.com/golang/go/issues/75623 encoding/json/v2: unable to make omitempty work with pointer or Optional type with goexperiment.jsonv2
	jsonV2.marshalKeepOptionalEmptyOptions = jsonv2.JoinOptions(append(commonMarshalOptions, jsonv1.OmitEmptyWithLegacySemantics(true))...)

	// Some legacy code uses case-insensitive matching (for example: parsing oci.ImageConfig)
	jsonV2.unmarshalCaseInsensitiveOptions = jsonv2.JoinOptions(jsonv2.MatchCaseInsensitiveNames(true))
}

func getDefaultJSONHandler() Interface {
	return &jsonV2
}

func MarshalKeepOptionalEmpty(v any) ([]byte, error) {
	return jsonv2.Marshal(v, jsonV2.marshalKeepOptionalEmptyOptions)
}

func MarshalDeterministic(v any) ([]byte, error) {
	return jsonv2.Marshal(v, jsonV2.marshalOptions, jsonv2.Deterministic(true))
}

func (j *JSONv2) Marshal(v any) ([]byte, error) {
	return jsonv2.Marshal(v, j.marshalOptions)
}

func (j *JSONv2) MarshalWriteRelaxed(w io.Writer, v any) error {
	return jsonv2.MarshalWrite(w, v, j.marshalRelaxedOptions)
}

func (j *JSONv2) Unmarshal(data []byte, v any) error {
	return jsonv2.Unmarshal(data, v, j.unmarshalOptions)
}

func (j *JSONv2) NewEncoder(writer io.Writer) Encoder {
	return &jsonV2Encoder{writer: writer, opts: j.marshalOptions}
}

func (j *JSONv2) NewDecoder(reader io.Reader) Decoder {
	return &jsonV2Decoder{reader: reader, opts: j.unmarshalOptions}
}

// Indent implements Interface using standard library (JSON v2 doesn't have Indent yet)
func (*JSONv2) Indent(dst *bytes.Buffer, src []byte, prefix, indent string) error {
	return jsonv1.Indent(dst, src, prefix, indent)
}

type jsonV2Encoder struct {
	writer io.Writer
	opts   jsonv2.Options
}

func (e *jsonV2Encoder) Encode(v any) error {
	return jsonv2.MarshalWrite(e.writer, v, e.opts)
}

type jsonV2Decoder struct {
	reader io.Reader
	opts   jsonv2.Options
}

func (d *jsonV2Decoder) Decode(v any) error {
	return jsonv2.UnmarshalRead(d.reader, v, d.opts)
}

func NewDecoderCaseInsensitive(reader io.Reader) Decoder {
	return &jsonV2Decoder{reader: reader, opts: jsonV2.unmarshalCaseInsensitiveOptions}
}

var ErrTooManyElements = util.NewInvalidArgumentErrorf("json: document has too many elements")

// NewLimitedDecoder counts the values of the whole document and rejects the one past maxElements before allocating it
func NewLimitedDecoder(reader io.Reader, maxElements int64) Decoder {
	return newLimitedDecoder(reader, jsonV2.unmarshalOptions, maxElements)
}

func NewLimitedDecoderCaseInsensitive(reader io.Reader, maxElements int64) Decoder {
	return newLimitedDecoder(reader, jsonV2.unmarshalCaseInsensitiveOptions, maxElements)
}

func newLimitedDecoder(reader io.Reader, options jsonv2.Options, maxElements int64) Decoder {
	var decoded int64
	return &jsonV2Decoder{reader: reader, opts: jsonv2.JoinOptions(options, jsonv2.WithUnmarshalers(jsonv2.UnmarshalFromFunc(func(*jsontext.Decoder, any) error {
		if decoded++; decoded > maxElements {
			return ErrTooManyElements
		}
		return errors.ErrUnsupported
	})))}
}

// IsDecodeError reports whether err comes from malformed JSON or a type mismatch rather than from reading the input
func IsDecodeError(err error) bool {
	_, isSyntactic := errors.AsType[*jsontext.SyntacticError](err)
	_, isSemantic := errors.AsType[*jsonv2.SemanticError](err)
	return isSyntactic || isSemantic
}

type Value = jsontext.Value

package bsonfmt

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
)

// ErrUnrepresentable reports a value the shell syntax cannot express exactly
// (for example deprecated types such as Symbol or DBPointer). Callers fall
// back to Canonical Extended JSON, which can express every BSON type.
var ErrUnrepresentable = errors.New("value cannot be written in shell syntax")

var identifier = regexp.MustCompile(`^[A-Za-z_$][A-Za-z0-9_$]*$`)

// Shell renders a document in mongo-shell syntax, indented by two spaces, in
// the form query.ParseShellDocument reads back: ObjectId("..."), ISODate("..."),
// NumberLong(..), NumberDecimal("..") and so on. Int32, Int64 and Double stay
// distinguishable (1, NumberLong(1), 1.0). Field order is preserved.
//
// Shell is a presentation of the document, not a proof of fidelity: callers
// that save the edited text must verify the round trip (see service.EditText).
func Shell(document bson.Raw) (string, error) {
	var out bytes.Buffer
	if err := writeDocument(&out, document, 0); err != nil {
		return "", err
	}
	return out.String(), nil
}

func indent(out *bytes.Buffer, level int) {
	out.WriteByte('\n')
	for range level {
		out.WriteString("  ")
	}
}

func writeDocument(out *bytes.Buffer, document bson.Raw, level int) error {
	elements, err := document.Elements()
	if err != nil {
		return fmt.Errorf("read document: %w", err)
	}
	if len(elements) == 0 {
		out.WriteString("{}")
		return nil
	}
	out.WriteByte('{')
	for index, element := range elements {
		if index > 0 {
			out.WriteByte(',')
		}
		indent(out, level+1)
		key := element.Key()
		if identifier.MatchString(key) {
			out.WriteString(key)
		} else {
			writeString(out, key)
		}
		out.WriteString(": ")
		value, err := element.ValueErr()
		if err != nil {
			return fmt.Errorf("read field %q: %w", key, err)
		}
		if err := writeValue(out, value, level+1); err != nil {
			return fmt.Errorf("field %q: %w", key, err)
		}
	}
	indent(out, level)
	out.WriteByte('}')
	return nil
}

func writeArray(out *bytes.Buffer, array bson.Raw, level int) error {
	values, err := bson.RawArray(array).Values()
	if err != nil {
		return fmt.Errorf("read array: %w", err)
	}
	if len(values) == 0 {
		out.WriteString("[]")
		return nil
	}
	out.WriteByte('[')
	for index, value := range values {
		if index > 0 {
			out.WriteByte(',')
		}
		indent(out, level+1)
		if err := writeValue(out, value, level+1); err != nil {
			return fmt.Errorf("index %d: %w", index, err)
		}
	}
	indent(out, level)
	out.WriteByte(']')
	return nil
}

func writeString(out *bytes.Buffer, text string) {
	var encoded bytes.Buffer
	encoder := json.NewEncoder(&encoded)
	encoder.SetEscapeHTML(false)
	_ = encoder.Encode(text) // encoding a string cannot fail
	out.Write(bytes.TrimRight(encoded.Bytes(), "\n"))
}

func writeValue(out *bytes.Buffer, value bson.RawValue, level int) error {
	switch value.Type {
	case bson.TypeDouble:
		writeDouble(out, value.Double())
	case bson.TypeString:
		writeString(out, value.StringValue())
	case bson.TypeEmbeddedDocument:
		return writeDocument(out, value.Document(), level)
	case bson.TypeArray:
		return writeArray(out, bson.Raw(value.Array()), level)
	case bson.TypeBinary:
		subtype, data := value.Binary()
		if subtype == bson.TypeBinaryUUID && len(data) == 16 {
			text := fmt.Sprintf("%x", data)
			fmt.Fprintf(out, "UUID(%q)", text[:8]+"-"+text[8:12]+"-"+text[12:16]+"-"+text[16:20]+"-"+text[20:])
			return nil
		}
		fmt.Fprintf(out, "BinData(%d, %q)", subtype, base64.StdEncoding.EncodeToString(data))
	case bson.TypeObjectID:
		fmt.Fprintf(out, "ObjectId(%q)", value.ObjectID().Hex())
	case bson.TypeBoolean:
		out.WriteString(strconv.FormatBool(value.Boolean()))
	case bson.TypeDateTime:
		milliseconds := value.DateTime()
		moment := time.UnixMilli(milliseconds).UTC()
		if moment.Year() < 0 || moment.Year() > 9999 {
			return fmt.Errorf("%w: date %d out of range", ErrUnrepresentable, milliseconds)
		}
		fmt.Fprintf(out, "ISODate(%q)", moment.Format("2006-01-02T15:04:05.000Z07:00"))
	case bson.TypeNull:
		out.WriteString("null")
	case bson.TypeRegex:
		pattern, options := value.Regex()
		if strings.ContainsAny(pattern, "/\n\r\\") {
			out.WriteString("RegExp(")
			writeString(out, pattern)
			out.WriteString(", ")
			writeString(out, options)
			out.WriteByte(')')
		} else {
			out.WriteString("/" + pattern + "/" + options)
		}
	case bson.TypeInt32:
		out.WriteString(strconv.FormatInt(int64(value.Int32()), 10))
	case bson.TypeTimestamp:
		seconds, increment := value.Timestamp()
		fmt.Fprintf(out, "Timestamp(%d, %d)", seconds, increment)
	case bson.TypeInt64:
		fmt.Fprintf(out, "NumberLong(%d)", value.Int64())
	case bson.TypeDecimal128:
		fmt.Fprintf(out, "NumberDecimal(%q)", value.Decimal128().String())
	case bson.TypeMinKey:
		out.WriteString("MinKey")
	case bson.TypeMaxKey:
		out.WriteString("MaxKey")
	default:
		return fmt.Errorf("%w: type %s", ErrUnrepresentable, value.Type)
	}
	return nil
}

// writeDouble always marks the number as floating point so it does not read
// back as an integer type.
func writeDouble(out *bytes.Buffer, number float64) {
	switch {
	case math.IsNaN(number):
		out.WriteString("NaN")
	case math.IsInf(number, 1):
		out.WriteString("Infinity")
	case math.IsInf(number, -1):
		out.WriteString("-Infinity")
	default:
		text := strconv.FormatFloat(number, 'g', -1, 64)
		if !strings.ContainsAny(text, ".eE") {
			text += ".0"
		}
		out.WriteString(text)
	}
}

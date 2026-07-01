package hush

import (
	"fmt"
	"reflect"
	"strconv"
	"strings"

	"github.com/go-playground/validator/v10"
)

var validate = validator.New(validator.WithRequiredStructEnabled())

// validateMaybe runs struct validation, treating non-struct inputs as "no rules".
func validateMaybe(v any) error {
	if err := validate.Struct(v); err != nil {
		if _, ok := err.(*validator.InvalidValidationError); ok {
			return nil
		}
		return err
	}
	return nil
}

// BindBody decodes the request body into a *T using the request codec and runs
// struct validation. On failure it writes a 400 and returns the error, so a
// handler can simply `return` on error.
func BindBody[T any](c *Ctx) (*T, error) {
	v := new(T)
	if body := c.Body(); len(body) > 0 {
		if err := c.Codec().Unmarshal(body, v); err != nil {
			c.Fail(400, "invalid request body: "+err.Error())
			return nil, err
		}
	}
	if err := validateMaybe(v); err != nil {
		c.Fail(400, err.Error())
		return nil, err
	}
	return v, nil
}

// BindQuery binds query-string parameters into a *T by struct tag `query:"name"`
// (falling back to the json tag, then the lowercased field name).
func BindQuery[T any](c *Ctx) (*T, error) {
	v := new(T)
	rv := reflect.ValueOf(v).Elem()
	if rv.Kind() == reflect.Struct {
		if err := bindStruct(rv, "query", c.Query); err != nil {
			c.Fail(400, err.Error())
			return nil, err
		}
	}
	if err := validateMaybe(v); err != nil {
		c.Fail(400, err.Error())
		return nil, err
	}
	return v, nil
}

// BindPath binds path parameters into a *T by struct tag `param:"name"`.
func BindPath[T any](c *Ctx) (*T, error) {
	v := new(T)
	rv := reflect.ValueOf(v).Elem()
	if rv.Kind() == reflect.Struct {
		if err := bindStruct(rv, "param", c.Param); err != nil {
			c.Fail(400, err.Error())
			return nil, err
		}
	}
	if err := validateMaybe(v); err != nil {
		c.Fail(400, err.Error())
		return nil, err
	}
	return v, nil
}

// Encode writes v as the response with the given status using the request codec,
// appending into the pooled scratch buffer.
func Encode[T any](c *Ctx, status int, v *T) error {
	cd := c.Codec()
	buf, err := cd.MarshalAppend(c.Scratch(), v)
	if err != nil {
		c.Fail(500, "encode error")
		return err
	}
	_, err = c.WriteEncoded(status, cd.ContentType(), buf)
	return err
}

func bindStruct(rv reflect.Value, tag string, get func(string) string) error {
	rt := rv.Type()
	for i := 0; i < rt.NumField(); i++ {
		fv := rv.Field(i)
		if !fv.CanSet() {
			continue
		}
		name := fieldName(rt.Field(i), tag)
		if name == "-" || name == "" {
			continue
		}
		raw := get(name)
		if raw == "" {
			continue
		}
		if err := setField(fv, raw); err != nil {
			return fmt.Errorf("field %q: %w", name, err)
		}
	}
	return nil
}

func fieldName(f reflect.StructField, tag string) string {
	if v := f.Tag.Get(tag); v != "" {
		return v
	}
	if v := f.Tag.Get("json"); v != "" {
		if i := strings.IndexByte(v, ','); i >= 0 {
			v = v[:i]
		}
		if v != "" {
			return v
		}
	}
	return strings.ToLower(f.Name)
}

func setField(fv reflect.Value, raw string) error {
	switch fv.Kind() {
	case reflect.String:
		fv.SetString(raw)
	case reflect.Bool:
		b, err := strconv.ParseBool(raw)
		if err != nil {
			return err
		}
		fv.SetBool(b)
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		n, err := strconv.ParseInt(raw, 10, 64)
		if err != nil {
			return err
		}
		fv.SetInt(n)
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		n, err := strconv.ParseUint(raw, 10, 64)
		if err != nil {
			return err
		}
		fv.SetUint(n)
	case reflect.Float32, reflect.Float64:
		n, err := strconv.ParseFloat(raw, 64)
		if err != nil {
			return err
		}
		fv.SetFloat(n)
	default:
		return fmt.Errorf("unsupported field kind %s", fv.Kind())
	}
	return nil
}

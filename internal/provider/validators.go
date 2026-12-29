package provider

import (
	"context"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/sntns/nemo/pkg/manifest"
)

// exactlyOneOfValidator checks that an object has exactly one of these
// attributes. The library has ExactlyOneOf, but its error shows internal paths
// that are hard to read.
type exactlyOneOfValidator struct {
	attributeNames []string
}

func (v exactlyOneOfValidator) Description(context.Context) string {
	return "exactly one of " + strings.Join(v.attributeNames, ", ")
}

func (v exactlyOneOfValidator) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

func (v exactlyOneOfValidator) ValidateObject(ctx context.Context, req validator.ObjectRequest, resp *validator.ObjectResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}

	givenNames := []string{}
	hasUnknownValue := false
	for _, attributeName := range v.attributeNames {
		attribute := req.ConfigValue.Attributes()[attributeName]
		if attribute.IsUnknown() {
			hasUnknownValue = true
			continue
		}
		if !attribute.IsNull() {
			givenNames = append(givenNames, attributeName)
		}
	}
	if len(givenNames) == 1 {
		return
	}
	if len(givenNames) > 1 {
		resp.Diagnostics.AddAttributeError(req.Path, "Set "+v.Description(ctx), "These attributes are set: "+strings.Join(givenNames, ", ")+".")
		return
	}
	// An unknown value may be null or not. Terraform validates again when it is
	// known.
	if !hasUnknownValue {
		resp.Diagnostics.AddAttributeError(req.Path, "Set "+v.Description(ctx), "None of these attributes is set.")
	}
}

// stackNameValidator checks the name of a stack as nemo does.
type stackNameValidator struct{}

func (v stackNameValidator) Description(context.Context) string {
	return "lowercase letters, digits, - and _, starting with a letter or a digit"
}

func (v stackNameValidator) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

func (v stackNameValidator) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	if err := manifest.ValidateStackName(req.ConfigValue.ValueString()); err != nil {
		resp.Diagnostics.AddAttributeError(req.Path, err.Error(), "")
	}
}

// durationValidator checks that a text is a duration of Go, such as 30m.
type durationValidator struct{}

func (v durationValidator) Description(context.Context) string {
	return "a duration such as 30m or 1h"
}

func (v durationValidator) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

func (v durationValidator) ValidateString(ctx context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	duration, err := time.ParseDuration(req.ConfigValue.ValueString())
	if err != nil {
		resp.Diagnostics.AddAttributeError(req.Path, "Set "+v.Description(ctx), err.Error())
		return
	}
	if duration < 0 {
		resp.Diagnostics.AddAttributeError(req.Path, "Set "+v.Description(ctx), "The duration is negative.")
	}
}

// otherNamesValidator checks that no key of a map is also in the map
// otherAttribute, which is beside it. nemo would silently use one of the two
// values.
type otherNamesValidator struct {
	otherAttribute string
}

func (v otherNamesValidator) Description(context.Context) string {
	return "names that are not in " + v.otherAttribute
}

func (v otherNamesValidator) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

func (v otherNamesValidator) ValidateMap(ctx context.Context, req validator.MapRequest, resp *validator.MapResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	var otherValues types.Map
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, req.Path.ParentPath().AtName(v.otherAttribute), &otherValues)...)
	if resp.Diagnostics.HasError() {
		return
	}
	values := req.ConfigValue.Elements()
	for _, name := range slices.Sorted(maps.Keys(values)) {
		otherValue, isInBoth := otherValues.Elements()[name]
		// A null value is not set. An unknown one is checked again when it is known.
		if isInBoth && isSet(values[name]) && isSet(otherValue) {
			resp.Diagnostics.AddAttributeError(req.Path, "Set "+name+" once", "It is also in "+v.otherAttribute+".")
		}
	}
}

func isSet(value attr.Value) bool {
	return !value.IsNull() && !value.IsUnknown()
}

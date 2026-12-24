package web

import (
	"fmt"
	"strings"
	"time"
)

// millilitresPerFluidOunce is the US customary fluid ounce. Sodapop stores
// every volume in millilitres and never rewrites it when the display units
// change.
const millilitresPerFluidOunce = 29.5735

// FormatVolume renders a stored millilitre value in the viewer's units.
func FormatVolume(ml int, units string) string {
	if units == "imperial" {
		return fmt.Sprintf("%.1f fl oz", float64(ml)/millilitresPerFluidOunce)
	}
	return fmt.Sprintf("%d ml", ml)
}

// FormatPer100 renders a value expressed per 100 ml in the viewer's units.
// Imperial output is per fluid ounce, scaled from the stored per-100 ml value.
// The value is accepted as any numeric type: Ent stores caffeine as an int and
// sugar as a float, and text/template will not coerce a typed field to a
// different function parameter type.
func FormatPer100(v any, units string) string {
	return formatPer100Label(numericValue(v), "", units)
}

func numericValue(v any) float64 {
	switch n := v.(type) {
	case float64:
		return n
	case float32:
		return float64(n)
	case int:
		return float64(n)
	case int64:
		return float64(n)
	case int32:
		return float64(n)
	default:
		return 0
	}
}

// templateVolume and templatePer100 are the metric defaults registered on the
// shared templates. Renderer.Render rebinds them per request when the viewer
// prefers imperial units.
func templateVolume(ml int) string { return FormatVolume(ml, "metric") }

func templatePer100(v any, label string) string {
	return formatPer100Label(numericValue(v), label, "metric")
}

// BeverageTypeLabel humanises the catalog beverage_type enum for display.
func BeverageTypeLabel(v any) string {
	switch fmt.Sprint(v) {
	case "soda":
		return "Soda"
	case "water":
		return "Water"
	case "tea":
		return "Tea"
	case "coffee":
		return "Coffee"
	case "na_beer":
		return "NA beer"
	case "na_wine":
		return "NA wine"
	case "na_spirit":
		return "NA spirits"
	case "other":
		return "Other"
	default:
		return "Soda"
	}
}

// PrepMethodLabel humanises the check-in prep_method enum. "none" renders as
// an empty string so templates can treat an unset method as absent.
func PrepMethodLabel(v any) string {
	switch fmt.Sprint(v) {
	case "tea_bag":
		return "Tea bag"
	case "loose_leaf":
		return "Loose leaf"
	case "cold_brew":
		return "Cold brew"
	case "matcha":
		return "Matcha"
	case "espresso":
		return "Espresso"
	case "pour_over":
		return "Pour-over"
	case "french_press":
		return "French press"
	case "aeropress":
		return "AeroPress"
	case "moka":
		return "Moka pot"
	case "drip":
		return "Drip"
	case "other":
		return "Other"
	case "none", "":
		return ""
	default:
		return ""
	}
}

func formatPer100Label(v float64, label, units string) string {
	if units == "imperial" {
		if label == "" {
			return fmt.Sprintf("%.1f / fl oz", v*millilitresPerFluidOunce/100)
		}
		return fmt.Sprintf("%.1f %s / fl oz", v*millilitresPerFluidOunce/100, label)
	}
	if label == "" {
		return fmt.Sprintf("%.1f / 100 ml", v)
	}
	return fmt.Sprintf("%.1f %s / 100 ml", v, label)
}

// parseFlexibleTime accepts the timestamp shapes Sodapop stores and renders:
// RFC 3339 (with or without fractional seconds), SQLite/Ent style timestamps,
// and plain calendar dates. It returns the parsed time unchanged when no layout
// matches so callers can fall back to the original text.
func parseFlexibleTime(raw string) (time.Time, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return time.Time{}, false
	}
	layouts := []string{
		time.RFC3339Nano,
		time.RFC3339,
		"2006-01-02 15:04:05.999999999Z07:00",
		"2006-01-02 15:04:05.999999999",
		"2006-01-02 15:04:05Z07:00",
		"2006-01-02 15:04:05",
		"2006-01-02T15:04:05",
		"2006-01-02",
	}
	for _, layout := range layouts {
		if t, err := time.Parse(layout, raw); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}

// FormatDate renders an RFC 3339 timestamp as an absolute calendar date in the
// Sodapop voice ("24 Dec 2026"). Unparseable or empty input is returned as-is
// so legacy values never disappear.
func FormatDate(raw string) string {
	t, ok := parseFlexibleTime(raw)
	if !ok {
		return strings.TrimSpace(raw)
	}
	return t.UTC().Format("2 Jan 2006")
}

// FormatDateTime renders an RFC 3339 timestamp with the exact UTC clock time
// ("24 Dec 2026, 11:29 UTC") for logs, notifications and session lists where
// the moment matters.
func FormatDateTime(raw string) string {
	t, ok := parseFlexibleTime(raw)
	if !ok {
		return strings.TrimSpace(raw)
	}
	return t.UTC().Format("2 Jan 2006, 15:04") + " UTC"
}

// FormatMonthYear renders a profile join timestamp as "Dec 2026".
func FormatMonthYear(raw string) string {
	t, ok := parseFlexibleTime(raw)
	if !ok {
		return strings.TrimSpace(raw)
	}
	return t.UTC().Format("Jan 2006")
}

// LifecycleLabel humanises a drink lifecycle status for display.
func LifecycleLabel(v any) string {
	switch strings.ToLower(strings.TrimSpace(fmt.Sprint(v))) {
	case "active":
		return "Active"
	case "limited":
		return "Limited"
	case "seasonal":
		return "Seasonal"
	case "discontinued":
		return "Discontinued"
	case "merged":
		return "Merged"
	case "provisional":
		return "Provisional"
	case "":
		return ""
	default:
		return titleCase(strings.ToLower(strings.TrimSpace(fmt.Sprint(v))))
	}
}

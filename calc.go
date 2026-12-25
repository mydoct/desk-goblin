package main

import (
	"errors"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
)

var percentOf = regexp.MustCompile(`(?i)%\s*of\b`)

// calculate evaluates everyday arithmetic, including "15% of 80".
func calculate(s string) (float64, error) {
	s = percentOf.ReplaceAllString(s, "/100*")
	s = strings.NewReplacer("×", "*", "÷", "/", "−", "-", "**", "^", ",", "", "$", "", "€", "", "£", "").Replace(s)
	p := &parser{s: strings.ToLower(s)}
	v, err := p.sum()
	if err != nil {
		return 0, err
	}
	if p.peek() != 0 {
		return 0, fmt.Errorf("could not understand %q", p.s[p.i:])
	}
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0, errors.New("that has no numeric answer (for example, dividing by zero)")
	}
	return v, nil
}

type parser struct {
	s     string
	i     int
	depth int
}

func (p *parser) peek() byte {
	for p.i < len(p.s) && (p.s[p.i] == ' ' || p.s[p.i] == '\t') {
		p.i++
	}
	if p.i >= len(p.s) {
		return 0
	}
	return p.s[p.i]
}

func (p *parser) sum() (float64, error) {
	if p.depth++; p.depth > 100 {
		return 0, errors.New("too many brackets")
	}
	defer func() { p.depth-- }()
	v, err := p.product()
	if err == nil && p.peek() == '%' {
		p.i++
		v /= 100
	}
	for err == nil {
		op := p.peek()
		if op != '+' && op != '-' {
			break
		}
		p.i++
		var r float64
		r, err = p.product()
		// "80 + 15%" means 80 plus 15 percent of 80.
		if p.peek() == '%' {
			p.i++
			r = v * r / 100
		}
		if op == '+' {
			v += r
		} else {
			v -= r
		}
	}
	return v, err
}

func (p *parser) product() (float64, error) {
	v, err := p.unary()
	for err == nil {
		op := p.peek()
		if op == '%' {
			// A percent sign followed by a value is a remainder, otherwise a percentage.
			save := p.i
			p.i++
			c := p.peek()
			if c >= '0' && c <= '9' || c == '(' {
				var r float64
				r, err = p.unary()
				v = math.Mod(v, r)
				continue
			}
			p.i = save
			return v, nil
		}
		if op != '*' && op != '/' {
			break
		}
		p.i++
		var r float64
		r, err = p.unary()
		if op == '*' {
			v *= r
		} else {
			v /= r
		}
	}
	return v, err
}

func (p *parser) unary() (float64, error) {
	neg := false
	for c := p.peek(); c == '-' || c == '+'; c = p.peek() {
		neg = neg != (c == '-')
		p.i++
	}
	v, err := p.power()
	if neg {
		v = -v
	}
	return v, err
}

func (p *parser) power() (float64, error) {
	v, err := p.atom()
	if err == nil && p.peek() == '^' {
		p.i++
		var r float64
		r, err = p.unary()
		v = math.Pow(v, r)
	}
	return v, err
}

var functions = map[string]func(float64) float64{
	"sqrt": math.Sqrt, "abs": math.Abs, "round": math.Round, "floor": math.Floor, "ceil": math.Ceil,
	"ln": math.Log, "log": math.Log10, "exp": math.Exp,
	"sin": math.Sin, "cos": math.Cos, "tan": math.Tan,
}

func (p *parser) atom() (float64, error) {
	c := p.peek()
	start := p.i
	switch {
	case c == '(':
		p.i++
		v, err := p.sum()
		if err == nil && p.peek() != ')' {
			err = errors.New("a bracket is not closed")
		}
		p.i++
		return v, err
	case c >= '0' && c <= '9' || c == '.':
		for p.i < len(p.s) && (p.s[p.i] >= '0' && p.s[p.i] <= '9' || p.s[p.i] == '.') {
			p.i++
		}
		return strconv.ParseFloat(p.s[start:p.i], 64)
	case c >= 'a' && c <= 'z':
		for p.i < len(p.s) && p.s[p.i] >= 'a' && p.s[p.i] <= 'z' {
			p.i++
		}
		switch name := p.s[start:p.i]; name {
		case "pi":
			return math.Pi, nil
		case "e":
			return math.E, nil
		default:
			f, ok := functions[name]
			if !ok || p.peek() != '(' {
				return 0, fmt.Errorf("unknown word %q", name)
			}
			v, err := p.atom()
			return f(v), err
		}
	}
	return 0, errors.New("the calculation is incomplete")
}

func number(v float64) string {
	if r := math.Round(v*1e10) / 1e10; math.Abs(v) < 1e12 && (r != 0 || v == 0) {
		return strconv.FormatFloat(r, 'f', -1, 64)
	}
	return strconv.FormatFloat(v, 'g', 10, 64)
}

type unit struct {
	kind   string
	factor float64
}

var units = map[string]unit{
	"mm": {"length", .001}, "cm": {"length", .01}, "m": {"length", 1}, "km": {"length", 1000},
	"in": {"length", .0254}, "ft": {"length", .3048}, "yd": {"length", .9144}, "mi": {"length", 1609.344},
	"mg": {"weight", 1e-6}, "g": {"weight", .001}, "kg": {"weight", 1}, "tonne": {"weight", 1000},
	"oz": {"weight", .028349523125}, "lb": {"weight", .45359237}, "stone": {"weight", 6.35029318},
	"ml": {"volume", .001}, "l": {"volume", 1}, "tsp": {"volume", .00492892159375}, "tbsp": {"volume", .01478676478125},
	"cup": {"volume", .2365882365}, "floz": {"volume", .0295735295625}, "pint": {"volume", .473176473}, "quart": {"volume", .946352946}, "gallon": {"volume", 3.785411784},
	"m2": {"area", 1}, "ft2": {"area", .09290304}, "acre": {"area", 4046.8564224}, "hectare": {"area", 1e4}, "km2": {"area", 1e6}, "mi2": {"area", 2589988.110336},
	"kmh": {"speed", 1 / 3.6}, "mph": {"speed", .44704}, "ms": {"speed", 1}, "knot": {"speed", 1852.0 / 3600},
	"kb": {"data", 1e3}, "mb": {"data", 1e6}, "gb": {"data", 1e9}, "tb": {"data", 1e12},
	"j": {"energy", 1}, "kj": {"energy", 1e3}, "cal": {"energy", 4.184}, "kcal": {"energy", 4184}, "kwh": {"energy", 3.6e6},
	"s": {"time", 1}, "min": {"time", 60}, "h": {"time", 3600}, "day": {"time", 86400}, "week": {"time", 604800},
	"c": {"temperature", 0}, "f": {"temperature", 0}, "k": {"temperature", 0},
}

var unitNames = map[string]string{
	"millimeter": "mm", "centimeter": "cm", "meter": "m", "kilometer": "km", "inch": "in", "inche": "in", "foot": "ft", "feet": "ft", "yard": "yd", "mile": "mi",
	"milligram": "mg", "gram": "g", "kilogram": "kg", "kilo": "kg", "ton": "tonne", "ounce": "oz", "pound": "lb",
	"milliliter": "ml", "liter": "l", "teaspoon": "tsp", "tablespoon": "tbsp", "fluidounce": "floz", "gal": "gallon",
	"sqm": "m2", "sqft": "ft2", "squaremeter": "m2", "squarefeet": "ft2", "squarefoot": "ft2", "ha": "hectare",
	"km/h": "kmh", "kph": "kmh", "m/s": "ms", "celsius": "c", "fahrenheit": "f", "kelvin": "k", "calorie": "cal", "kilocalorie": "kcal",
	"second": "s", "sec": "s", "minute": "min", "hour": "h", "hr": "h",
}

func findUnit(s string) (string, unit, bool) {
	s = strings.NewReplacer(" ", "", "°", "", "²", "2", "^", "", ".", "", "metre", "meter", "litre", "liter").Replace(strings.ToLower(s))
	for _, n := range []string{s, strings.TrimSuffix(s, "s")} {
		if a, ok := unitNames[n]; ok {
			n = a
		}
		if u, ok := units[n]; ok {
			return n, u, true
		}
	}
	return s, unit{}, false
}

func convert(v float64, from, to string) (float64, error) {
	fn, f, ok1 := findUnit(from)
	tn, t, ok2 := findUnit(to)
	if !ok1 || !ok2 {
		return 0, fmt.Errorf("unknown unit %q or %q", from, to)
	}
	if f.kind != t.kind {
		return 0, fmt.Errorf("%s is a %s and %s is a %s, so they can't be converted", from, f.kind, to, t.kind)
	}
	if f.kind != "temperature" {
		return v * f.factor / t.factor, nil
	}
	c := v
	switch fn {
	case "f":
		c = (v - 32) * 5 / 9
	case "k":
		c = v - 273.15
	}
	switch tn {
	case "f":
		c = c*9/5 + 32
	case "k":
		c += 273.15
	}
	return c, nil
}

package outshine

// unit is one unit of CONVERT. factor is its size in the group's base unit.
// prefix is 0 for units without metric prefixes, else the power that a
// prefix is raised to: 1, or 2 and 3 for squares and cubes.
type unit struct {
	group  int
	factor float64
	prefix int
	binary bool // also takes ki, Mi, Gi ...
}

const temperature = 7

var units = map[string]unit{
	// Weight and mass, in grams.
	"LTON":     {group: 0, factor: 1016046.9088},
	"brton":    {group: 0, factor: 1016046.9088},
	"cwt":      {group: 0, factor: 45359.237},
	"g":        {group: 0, factor: 1, prefix: 1},
	"grain":    {group: 0, factor: 0.06479891},
	"hweight":  {group: 0, factor: 50802.34544},
	"lbm":      {group: 0, factor: 453.59237},
	"lcwt":     {group: 0, factor: 50802.34544},
	"ozm":      {group: 0, factor: 28.349523125},
	"sg":       {group: 0, factor: 14593.902937206365},
	"shweight": {group: 0, factor: 45359.237},
	"stone":    {group: 0, factor: 6350.29318},
	"ton":      {group: 0, factor: 907184.74},
	"u":        {group: 0, factor: 1.6605390666e-24, prefix: 1},
	"uk_cwt":   {group: 0, factor: 50802.34544},
	"uk_ton":   {group: 0, factor: 1016046.9088},

	// Distance, in metres.
	"Nmi":       {group: 1, factor: 1852},
	"Pica":      {group: 1, factor: 0.00035277777777777776},
	"Picapt":    {group: 1, factor: 0.00035277777777777776},
	"ang":       {group: 1, factor: 1e-10, prefix: 1},
	"ell":       {group: 1, factor: 1.143},
	"ft":        {group: 1, factor: 0.3048},
	"in":        {group: 1, factor: 0.0254},
	"ly":        {group: 1, factor: 9460730472580800, prefix: 1},
	"m":         {group: 1, factor: 1, prefix: 1},
	"mi":        {group: 1, factor: 1609.344},
	"parsec":    {group: 1, factor: 3.085677581491367e+16, prefix: 1},
	"pc":        {group: 1, factor: 3.085677581491367e+16, prefix: 1},
	"pica":      {group: 1, factor: 0.004233333333333334},
	"survey_mi": {group: 1, factor: 1609.3472186944373},
	"yd":        {group: 1, factor: 0.9144},

	// Time, in seconds.
	"d":   {group: 2, factor: 86400},
	"day": {group: 2, factor: 86400},
	"hr":  {group: 2, factor: 3600},
	"min": {group: 2, factor: 60},
	"mn":  {group: 2, factor: 60},
	"s":   {group: 2, factor: 1, prefix: 1},
	"sec": {group: 2, factor: 1, prefix: 1},
	"yr":  {group: 2, factor: 31557600},

	// Pressure, in pascals.
	"Pa":   {group: 3, factor: 1, prefix: 1},
	"Torr": {group: 3, factor: 133.32236842105263},
	"at":   {group: 3, factor: 101325, prefix: 1},
	"atm":  {group: 3, factor: 101325, prefix: 1},
	"mmHg": {group: 3, factor: 133.32236842105263, prefix: 1},
	"p":    {group: 3, factor: 1, prefix: 1},
	"psi":  {group: 3, factor: 6894.757293168362},

	// Force, in newtons.
	"N":    {group: 4, factor: 1, prefix: 1},
	"dy":   {group: 4, factor: 1e-05, prefix: 1},
	"dyn":  {group: 4, factor: 1e-05, prefix: 1},
	"lbf":  {group: 4, factor: 4.4482216152605},
	"pond": {group: 4, factor: 0.00980665, prefix: 1},

	// Energy, in joules.
	"BTU": {group: 5, factor: 1055.05585262},
	"HPh": {group: 5, factor: 2684519.537696173},
	"J":   {group: 5, factor: 1, prefix: 1},
	"Wh":  {group: 5, factor: 3600, prefix: 1},
	"btu": {group: 5, factor: 1055.05585262},
	"c":   {group: 5, factor: 4.184, prefix: 1},
	"cal": {group: 5, factor: 4.1868, prefix: 1},
	"e":   {group: 5, factor: 1e-07, prefix: 1},
	"eV":  {group: 5, factor: 1.602176634e-19, prefix: 1},
	"ev":  {group: 5, factor: 1.602176634e-19, prefix: 1},
	"flb": {group: 5, factor: 1.3558179483314003},
	"hh":  {group: 5, factor: 2684519.537696173},
	"wh":  {group: 5, factor: 3600, prefix: 1},

	// Power, in watts.
	"HP": {group: 6, factor: 745.6998715822702},
	"PS": {group: 6, factor: 735.49875},
	"W":  {group: 6, factor: 1, prefix: 1},
	"h":  {group: 6, factor: 745.6998715822702},
	"w":  {group: 6, factor: 1, prefix: 1},

	// Temperature: see convert.
	"C":    {group: 7},
	"F":    {group: 7},
	"K":    {group: 7, factor: 1, prefix: 1},
	"Rank": {group: 7},
	"Reau": {group: 7},
	"cel":  {group: 7},
	"fah":  {group: 7},
	"kel":  {group: 7, factor: 1, prefix: 1},

	// Volume, in litres.
	"GRT":    {group: 8, factor: 2831.6846592},
	"L":      {group: 8, factor: 1, prefix: 1},
	"MTON":   {group: 8, factor: 1132.67386368},
	"Nmi3":   {group: 8, factor: 6352182208000},
	"ang3":   {group: 8, factor: 1e-27, prefix: 3},
	"barrel": {group: 8, factor: 158.987294928},
	"bushel": {group: 8, factor: 35.23907016688},
	"cup":    {group: 8, factor: 0.2365882365},
	"ft3":    {group: 8, factor: 28.316846592},
	"gal":    {group: 8, factor: 3.785411784},
	"in3":    {group: 8, factor: 0.016387064},
	"l":      {group: 8, factor: 1, prefix: 1},
	"lt":     {group: 8, factor: 1, prefix: 1},
	"m3":     {group: 8, factor: 1000, prefix: 3},
	"mi3":    {group: 8, factor: 4168181825440.5796},
	"oz":     {group: 8, factor: 0.0295735295625},
	"pt":     {group: 8, factor: 0.473176473},
	"qt":     {group: 8, factor: 0.946352946},
	"regton": {group: 8, factor: 2831.6846592},
	"tbs":    {group: 8, factor: 0.01478676478125},
	"tsp":    {group: 8, factor: 0.00492892159375},
	"tspm":   {group: 8, factor: 0.005},
	"uk_gal": {group: 8, factor: 4.54609},
	"uk_pt":  {group: 8, factor: 0.56826125},
	"uk_qt":  {group: 8, factor: 1.1365225},
	"us_pt":  {group: 8, factor: 0.473176473},
	"yd3":    {group: 8, factor: 764.554857984},

	// Area, in square metres.
	"Morgen":  {group: 9, factor: 2500},
	"Nmi2":    {group: 9, factor: 3429904},
	"ang2":    {group: 9, factor: 1e-20, prefix: 2},
	"ar":      {group: 9, factor: 100, prefix: 1},
	"ft2":     {group: 9, factor: 0.09290304},
	"ha":      {group: 9, factor: 10000},
	"in2":     {group: 9, factor: 0.00064516},
	"m2":      {group: 9, factor: 1, prefix: 2},
	"mi2":     {group: 9, factor: 2589988.110336},
	"uk_acre": {group: 9, factor: 4046.8564224},
	"us_acre": {group: 9, factor: 4046.872609874252},
	"yd2":     {group: 9, factor: 0.83612736},

	// Information, in bits.
	"bit":  {group: 10, factor: 1, prefix: 1, binary: true},
	"byte": {group: 10, factor: 8, prefix: 1, binary: true},

	// Speed, in metres per second.
	"admkn": {group: 11, factor: 0.5147733333333333},
	"kn":    {group: 11, factor: 0.5144444444444445},
	"m/h":   {group: 11, factor: 0.0002777777777777778, prefix: 1},
	"m/hr":  {group: 11, factor: 0.0002777777777777778, prefix: 1},
	"m/s":   {group: 11, factor: 1, prefix: 1},
	"m/sec": {group: 11, factor: 1, prefix: 1},
	"mph":   {group: 11, factor: 0.44704},
}

var metric = map[string]float64{"Y": 1e24, "Z": 1e21, "E": 1e18, "P": 1e15, "T": 1e12, "G": 1e9, "M": 1e6,
	"k": 1e3, "h": 100, "da": 10, "e": 10, "d": 0.1, "c": 0.01, "m": 1e-3, "u": 1e-6, "n": 1e-9,
	"p": 1e-12, "f": 1e-15, "a": 1e-18, "z": 1e-21, "y": 1e-24}

var binary = map[string]float64{"ki": 1 << 10, "Mi": 1 << 20, "Gi": 1 << 30, "Ti": 1 << 40,
	"Pi": 1 << 50, "Ei": 1 << 60, "Zi": 1 << 70, "Yi": 1 << 80}

// findUnit finds a unit with or without a prefix; scale is the prefix's.
func findUnit(s string) (u unit, name string, scale float64, ok bool) {
	if u, ok = units[s]; ok {
		return u, s, 1, true
	}
	for i := 1; i <= 2 && i < len(s); i++ {
		name = s[i:]
		if u, ok = units[name]; !ok || u.prefix == 0 {
			continue
		}
		if f := binary[s[:i]]; f != 0 && u.binary {
			return u, name, f, true
		}
		if f := metric[s[:i]]; f != 0 {
			scale = 1
			for range u.prefix {
				scale *= f
			}
			return u, name, scale, true
		}
	}
	return unit{}, "", 0, false
}

// kelvin turns a temperature into kelvins, and fromKelvin back.
func kelvin(x float64, u string) float64 {
	switch u {
	case "C", "cel":
		return x + 273.15
	case "F", "fah":
		return (x + 459.67) * 5 / 9
	case "Rank":
		return x * 5 / 9
	case "Reau":
		return x*1.25 + 273.15
	}
	return x
}

func fromKelvin(x float64, u string) float64 {
	switch u {
	case "C", "cel":
		return x - 273.15
	case "F", "fah":
		return x*9/5 - 459.67
	case "Rank":
		return x * 9 / 5
	case "Reau":
		return (x - 273.15) * 0.8
	}
	return x
}

func convert(x float64, from, to string) (float64, bool) {
	u, un, us, ok := findUnit(from)
	v, vn, vs, ok2 := findUnit(to)
	if !ok || !ok2 || u.group != v.group {
		return 0, false
	}
	if u.group == temperature {
		if un == vn {
			return x * us / vs, true
		}
		return round15(fromKelvin(kelvin(x*us, un), vn) / vs), true
	}
	if from == to {
		return x, true
	}
	return round15(x * (u.factor * us) / (v.factor * vs)), true
}

func convertFunc(e *eval, a []operand) operand {
	x, err := e.num(a[0])
	if err != noErr {
		return bad(err)
	}
	from, err := e.text(a[1])
	if err != noErr {
		return bad(err)
	}
	to, err := e.text(a[2])
	if err != noErr {
		return bad(err)
	}
	r, ok := convert(x, from, to)
	if !ok {
		return bad(ErrNA)
	}
	return num(r)
}

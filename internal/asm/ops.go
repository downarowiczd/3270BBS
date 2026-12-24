// Package asm is the timesharing assembler: a System/360 assembler with the
// ASSIST macros, and a machine that runs what it makes.
package asm

import "golang.org/x/text/encoding/charmap"

type format int

const (
	fRR   format = iota // R1,R2
	fRX                 // R1,D2(X2,B2)
	fRS                 // R1,R3,D2(B2)
	fRSS                // R1,D2(B2), the shifts
	fSI                 // D1(B1),I2
	fS1                 // D1(B1), TS
	fSS1                // D1(L,B1),D2(B2)
	fSS2                // D1(L1,B1),D2(L2,B2)
	fSRP                // D1(L1,B1),D2(B2),I3
	fBR                 // R2, an extended BCR
	fBC                 // D2(X2,B2), an extended BC
	fMask               // M1 with the operands of RX or RR: BC, BCR
)

type op struct {
	name string
	code byte
	form format
	mask byte // of the extended branches
}

func (o *op) size() int {
	switch o.form {
	case fRR, fBR:
		return 2
	case fSS1, fSS2, fSRP:
		return 6
	}
	return 4
}

var (
	ops    = map[string]*op{}
	byCode [256]*op
)

func init() {
	add := func(form format, list ...any) {
		for i := 0; i < len(list); i += 2 {
			o := &op{name: list[i].(string), code: byte(list[i+1].(int)), form: form}
			ops[o.name] = o
			byCode[o.code] = o
		}
	}
	add(fRR, "BALR", 0x05, "BCTR", 0x06, "BCR", 0x07, "BSM", 0x0B, "BASSM", 0x0C, "BASR", 0x0D,
		"MVCL", 0x0E, "CLCL", 0x0F, "LPR", 0x10, "LNR", 0x11, "LTR", 0x12, "LCR", 0x13,
		"NR", 0x14, "CLR", 0x15, "OR", 0x16, "XR", 0x17, "LR", 0x18, "CR", 0x19,
		"AR", 0x1A, "SR", 0x1B, "MR", 0x1C, "DR", 0x1D, "ALR", 0x1E, "SLR", 0x1F)
	add(fRX, "STH", 0x40, "LA", 0x41, "STC", 0x42, "IC", 0x43, "EX", 0x44, "BAL", 0x45,
		"BCT", 0x46, "BC", 0x47, "LH", 0x48, "CH", 0x49, "AH", 0x4A, "SH", 0x4B, "MH", 0x4C,
		"BAS", 0x4D, "CVD", 0x4E, "CVB", 0x4F, "ST", 0x50, "N", 0x54, "CL", 0x55, "O", 0x56,
		"X", 0x57, "L", 0x58, "C", 0x59, "A", 0x5A, "S", 0x5B, "M", 0x5C, "D", 0x5D,
		"AL", 0x5E, "SL", 0x5F)
	add(fRS, "BXH", 0x86, "BXLE", 0x87, "STM", 0x90, "LM", 0x98, "CS", 0xBA, "CDS", 0xBB,
		"CLM", 0xBD, "STCM", 0xBE, "ICM", 0xBF)
	add(fRSS, "SRL", 0x88, "SLL", 0x89, "SRA", 0x8A, "SLA", 0x8B, "SRDL", 0x8C, "SLDL", 0x8D,
		"SRDA", 0x8E, "SLDA", 0x8F)
	add(fSI, "TM", 0x91, "MVI", 0x92, "NI", 0x94, "CLI", 0x95, "OI", 0x96, "XI", 0x97)
	add(fS1, "TS", 0x93)
	add(fSS1, "MVN", 0xD1, "MVC", 0xD2, "MVZ", 0xD3, "NC", 0xD4, "CLC", 0xD5, "OC", 0xD6,
		"XC", 0xD7, "TR", 0xDC, "TRT", 0xDD, "ED", 0xDE, "EDMK", 0xDF, "MVCIN", 0xE8)
	add(fSS2, "MVO", 0xF1, "PACK", 0xF2, "UNPK", 0xF3, "ZAP", 0xF8, "CP", 0xF9, "AP", 0xFA,
		"SP", 0xFB, "MP", 0xFC, "DP", 0xFD)
	add(fSRP, "SRP", 0xF0)

	for name, m := range map[string]byte{"B": 15, "BE": 8, "BNE": 7, "BH": 2, "BL": 4, "BNH": 13, "BNL": 11,
		"BP": 2, "BM": 4, "BZ": 8, "BNZ": 7, "BO": 1, "BNO": 14, "BNP": 13, "BNM": 11, "NOP": 0} {
		ops[name] = &op{name, 0x47, fBC, m}
		if name != "NOP" {
			name += "R"
		} else {
			name = "NOPR"
		}
		ops[name] = &op{name, 0x07, fBR, m}
	}
}

// Instructions of the machine that this one does not have.
var missing = map[string]bool{}

func init() {
	for _, n := range []string{"LE", "LER", "LD", "LDR", "STE", "STD", "AE", "AER", "AD", "ADR", "SE", "SER",
		"SD", "SDR", "ME", "MER", "MD", "MDR", "DE", "DER", "DD", "DDR", "CE", "CER", "CD", "CDR", "AW", "AWR",
		"AU", "AUR", "SW", "SWR", "SU", "SUR", "HDR", "HER", "LTER", "LTDR", "LCER", "LCDR", "LNER", "LNDR",
		"LPER", "LPDR", "MXD", "MXDR", "MXR", "SIO", "TIO", "HIO", "TCH", "SSM", "LPSW", "SPM", "ISK", "SSK",
		"RDD", "WRD", "DIAG", "SVC"} {
		missing[n] = true
	}
}

var macros = map[string]bool{"XREAD": true, "XPRNT": true, "XPNCH": true, "XDUMP": true, "XDECI": true, "XDECO": true,
	"XHEXI": true, "XHEXO": true, "XLIMD": true, "XGET": true, "XPUT": true, "WTO": true, "SAVE": true, "RETURN": true,
	"YREGS": true}

var directives = map[string]bool{"START": true, "END": true, "CSECT": true, "DSECT": true, "USING": true, "DROP": true,
	"DC": true, "DS": true, "EQU": true, "ORG": true, "LTORG": true, "ENTRY": true, "EXTRN": true, "PRINT": true,
	"TITLE": true, "EJECT": true, "SPACE": true, "COPY": true, "CNOP": true}

// Storage holds EBCDIC, code page 037.
var toEBCDIC, toASCII [256]byte

func init() {
	for i := range 256 {
		toEBCDIC[i], toASCII[i] = 0x6F, '.'
	}
	for i := range 256 {
		if r := charmap.CodePage037.DecodeByte(byte(i)); r >= 32 && r < 127 {
			toASCII[i], toEBCDIC[r] = byte(r), byte(i)
		}
	}
	toEBCDIC['\t'] = 0x40
}

func encode(s string) []byte {
	b := make([]byte, 0, len(s))
	for _, r := range s {
		if r > 255 {
			r = '?'
		}
		b = append(b, toEBCDIC[r])
	}
	return b
}

func decode(b []byte) string {
	out := make([]byte, len(b))
	for i, c := range b {
		out[i] = toASCII[c]
	}
	return string(out)
}

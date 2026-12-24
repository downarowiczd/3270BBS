package outshine

import (
	"strings"
	"time"
)

// sampleRows are the cells of the built-in example, its columns separated by
// tabs: the entries of A, B and C, the formats of B and C, and the colour of
// a heading.
var sampleRows = []string{
	`="== SAMPLE SHEET =="					WHITE`,
	`Cursor on a cell + Enter`,
	`shows its formula above.`,
	`F1 on a function = help`,
	`/SAVE name keeps a copy`,
	``,
	`="== MATH =="					YELLOW`,
	`Numbers	12	30`,
	`More numbers	7.5	-4`,
	`SUM of B8:C9	=SUM(B8:C9)`,
	`ROUND(PI(),4)	=ROUND(PI(),4)`,
	`MOD(30,12)	=MOD(C8,B8)`,
	`POWER(2,10) and SQRT	=POWER(2,10)	=SQRT(B13)`,
	`SUMIF > 10	=SUMIF(B8:C9,">10")`,
	`PRODUCT, ABS, INT	=PRODUCT(B8,ABS(C9),INT(B9))`,
	``,
	`="== STATISTICS =="					TURQUOISE`,
	`Data x (B) and y (C)	3	9`,
	`	2	7`,
	`	4	12`,
	`	5	15`,
	`	6	17`,
	`AVERAGE and MEDIAN	=AVERAGE(B18:B22)	=MEDIAN(C18:C22)`,
	`STDEV (sample)	=STDEV(B18:B22)		FIXED 4`,
	`MAX and MIN	=MAX(C18:C22)	=MIN(C18:C22)`,
	`CORREL of x and y	=CORREL(B18:B22,C18:C22)		FIXED 4`,
	`SLOPE and FORECAST(7)	=SLOPE(C18:C22,B18:B22)	=FORECAST(7,C18:C22,B18:B22)`,
	``,
	`="== BUSINESS: A LOAN =="					PINK`,
	`Loan amount	200000		CUR 2`,
	`Interest per year	0.05		PCT 2`,
	`Years	30`,
	`PMT: monthly payment	=PMT(B31/12,B32*12,B30)		CUR 2`,
	`IPMT/PPMT month 1	=IPMT(B31/12,1,B32*12,B30)	=PPMT(B31/12,1,B32*12,B30)	CUR 2	CUR 2`,
	`NPER at $1500/month	=NPER(B31/12,-1500,B30)		FIXED 1`,
	`RATE back from PMT	=RATE(B32*12,B33,B30)*12		PCT 2`,
	`PV of that payment	=PV(B31/12,B32*12,B33)		CUR 2`,
	`FV: $100/month 10 yrs 6%	=FV(0.06/12,120,-100)		CUR 2`,
	`Cash flows and dates	-10000	2008-01-01		DATE`,
	`	2750	2008-03-01		DATE`,
	`	4250	2008-10-30		DATE`,
	`	3250	2009-02-15		DATE`,
	`	2750	2009-04-01		DATE`,
	`NPV at 10% and IRR	=NPV(0.1,B40:B43)+B39	=IRR(B39:B43)	CUR 2	PCT 2`,
	`XNPV at 9% and XIRR	=XNPV(0.09,B39:B43,C39:C43)	=XIRR(B39:B43,C39:C43)	CUR 2	PCT 2`,
	`SLN and DDB year 1	=SLN(30000,7500,10)	=DDB(2400,300,10,1)	CUR 2	CUR 2`,
	``,
	`="== DATE AND TIME =="					GREEN`,
	`TODAY and a DATE	=TODAY()	=DATE(2026,11,23)	DATE	DATE`,
	`DATEDIF years since 2000	=DATEDIF(DATE(2000,5,15),C49,"Y")`,
	`EDATE +1 and EOMONTH	=EDATE(C49,1)	=EOMONTH(C49,0)	DATE	DATE`,
	`NETWORKDAYS in Dec 2026	=NETWORKDAYS(DATE(2026,12,1),DATE(2026,12,31))`,
	`WORKDAY 10 work days on	=WORKDAY(C49,10)		ISO`,
	`YEARFRAC and WEEKDAY	=YEARFRAC(DATE(2026,1,1),C49)	=WEEKDAY(C49)	FIXED 4`,
	`TIME(14,30,0) and HOUR	=TIME(14,30,0)	=HOUR(B55)	TIME`,
	``,
	`="== UNIT CONVERSION =="					BLUE`,
	`1 gal in l, 100 C in F	=CONVERT(1,"gal","l")	=CONVERT(100,"C","F")`,
	`1 mi in km, 1 kg in lbm	=CONVERT(1,"mi","km")	=CONVERT(1,"kg","lbm")		FIXED 4`,
	`1 atm in psi	=CONVERT(1,"atm","psi")		FIXED 3`,
	``,
	`="== LOGIC AND TEXT =="					RED`,
	`IF B8 > 10	=IF(B8>10,"big","small")`,
	`IFERROR of 1/0	=IFERROR(1/0,"div by 0")`,
	`AND and OR	=AND(B8>1,C8>1)	=OR(B8>100,C8>1)`,
	`CONCATENATE	=CONCATENATE("Total ",B10)`,
	`LEFT and MID	=LEFT("Mainframe",4)	=MID("Mainframe",5,5)`,
	`TEXT and UPPER	=TEXT(1234.5,"#,##0.00")	=UPPER("ibm 3270")`,
	``,
	`="== LOOKUP =="					WHITE`,
	`Table: code (B), name (C)	1	Apple`,
	`	2	Banana`,
	`	3	Cherry`,
	`VLOOKUP code 2	=VLOOKUP(2,B71:C73,2,FALSE)`,
	`INDEX/MATCH Cherry	=INDEX(B71:B73,MATCH("Cherry",C71:C73,0))`,
	`CHOOSE(3,...)	=CHOOSE(3,"red","green","blue")`,
}

// Sample is the built-in example with every group of functions.
func Sample(order DateOrder, clock func() time.Time) *Sheet {
	s := New(order, clock)
	s.Name = SampleName
	s.widths[0], s.widths[1], s.widths[2] = 26, 14, 14
	for row, l := range sampleRows {
		part := append(strings.Split(l, "\t"), "", "", "", "", "")
		color, _ := ParseColor(part[5])
		for col := range 3 {
			c := &Cell{}
			if part[col] != "" {
				var err error
				if c, err = build(part[col], nil, order); err != nil {
					panic(err) // a mistake in the table above
				}
			}
			if col > 0 && part[col+2] != "" {
				c.Format, _ = ParseFormat(strings.Fields(part[col+2]))
			}
			if c.Format.Color = color; c.Raw != "" || c.Format != (Format{}) {
				s.cells[key(col, row)] = c
			}
		}
	}
	s.Recalc()
	return s
}

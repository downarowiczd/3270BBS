BIG      START 0
         SAVE  (14,12)
         BASR  R12,0
         USING *,R12
         ST    R13,SAVE+4
         LA    R13,SAVE
         LA    R4,TABLE            POINT AT THE FIRST ENTRY
         LA    R6,4                SIZE
         LA    R7,TABEND-4
         SR    R5,R5
NEXT     A     R5,0(,R4)
         BXLE  R4,R6,NEXT
         ST    R5,SUM
         BAL   R10,SHOW
         M     R4,=F'3'
         D     R4,=F'7'
         LR    R5,R4
         BAL   R10,SHOW
* DECIMAL
         ZAP   WORK,=P'12345'
         MP    WORK,=P'678'
         BAS   R10,SHOWDEC
         DP    WORK,=P'7'
         ZAP   DWORD,WORK(L'WORK-1)
         ZAP   WORK,DWORD
         BAS   R10,SHOWDEC
         SRP   WORK,64-2,5
         BAS   R10,SHOWDEC
         SP    WORK,=PL3'99999'
         BAS   R10,SHOWDEC
         BC    4,MINUS
         WTO   'NOT NEGATIVE'
MINUS    DS    0H
* TRT
         LA    R1,TEXT+L'TEXT
         TRT   TEXT,BLANKS
         BZ    NONE
         LR    R3,R1
         LA    R4,TEXT
         SR    R3,R4
         BCTR  R3,0
         EX    R3,MOVE
         XPRNT LINE,20
NONE     EQU   *
         LA    R8,AREA
         USING REC,R8
         MVC   RNAME,=CL8'MOSHE'
         MVI   RCODE,C'A'
         OI    RCODE,X'0F'
         LH    R5,=H'-3'
         SLA   R5,4
         STCM  R5,B'0011',RNUM
         DROP  R8
         XDUMP AREA,RECLEN
         LA    R2,LINE2
         LA    R3,30
         LA    R14,LINE3
         LR    R15,R3
         MVCL  R2,R14
         XPRNT LINE2,30
         MVCIN LINE2+1(5),=C'ABCDE'+4
         XPRNT LINE2,(R3)
         XPRNT LINE2,30
         L     R3,=A(SHOW)
         ICM   R0,7,=X'000000'
         BNZ   NONE
         L     R13,SAVE+4
         RETURN (14,12),RC=4
MOVE     MVC   LINE+1(0),TEXT
SHOW     XDECO R5,NUM
         XPRNT NUM-1,13
         BR    R10
SHOWDEC  MVC   EDIT,PATTERN
         ED    EDIT,WORK
         XPRNT EDIT,L'EDIT
         BR    R10
SAVE     DS    18F
TABLE    DC    F'10,20,30',2F'5'
TABEND   EQU   *
SUM      DS    F
DWORD    DS    D
WORK     DS    PL6
PATTERN  DC    X'402020206B2020206B2020214B202060'
EDIT     DS    CL(L'PATTERN)
         DC    C' '
NUM      DS    CL12
TEXT     DC    C'SPLIT HERE'
LINE     DC    CL20' '
LINE2    DS    CL30
LINE3    DC    CL30'0IT''S A && B'
BLANKS   DC    256X'00'
         ORG   BLANKS+C' '
         DC    X'01'
         ORG
AREA     DS    XL(RECLEN)
REC      DSECT
RNAME    DS    CL8
RCODE    DS    C
RNUM     DS    XL2
RECLEN   EQU   *-REC
         YREGS
         END   BIG

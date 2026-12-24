         PRINT GEN
TESTWTO  CSECT
         SAVE  (14,12)
         BASR  R12,0
         USING *,R12
         ST    R13,SAVEA+4
         LA    R13,SAVEA
         LA    R5,23               ARBITRARY VALUE
         CVD   R5,NUMDEC
         UNPK  UNDEC,NUMDEC+1(7)
         OI    UNDEC+7,X'F0'
         MVC   WTOLIST+20(8),UNDEC
         WTO   MF=(E,WTOLIST)
         WTO   'INLINE'
         L     R13,SAVEA+4
         RETURN (14,12),RC=4
SAVEA    DS    18F
NUMDEC   DS    D
UNDEC    DS    CL8
WTOLIST  DC    H'28',H'0',CL24'REG R5 VALUE    XXXXXXXX'
         YREGS
         END   TESTWTO

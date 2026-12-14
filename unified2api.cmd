@echo off
setlocal
set "CFG=%~dp0data\config.json"
if not exist "%CFG%" set "CFG=%~dp0config.json"
"%~dp0unified2api.exe" -config "%CFG%" %*
endlocal

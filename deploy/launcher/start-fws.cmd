@echo off
rem Double-click to start flooding-web-search and open its page.
title flooding-web-search
if not exist "%~dp0fws.exe" (
  echo fws.exe was not found. Extract all files from the ZIP first, then run this file again.
  pause
  exit /b 1
)
"%~dp0fws.exe" start %*
if errorlevel 1 pause

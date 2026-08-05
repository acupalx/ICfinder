//go:build !debug

package main

import "github.com/gin-gonic/gin"

func registerDebugRoutes(_ *gin.Engine) {}

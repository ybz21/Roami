package api

import (
	"github.com/gin-gonic/gin"
	"github.com/ybz21/Roami/internal/api/files"
)

func (a *API) FS(c *gin.Context)           { files.FS(c) }
func (a *API) File(c *gin.Context)         { files.File(c) }
func (a *API) FileCopy(c *gin.Context)     { files.FileCopy(c) }
func (a *API) FileDelete(c *gin.Context)   { files.FileDelete(c) }
func (a *API) FileDownload(c *gin.Context) { files.FileDownload(c) }
func (a *API) FileMkdir(c *gin.Context)    { files.FileMkdir(c) }
func (a *API) FileMove(c *gin.Context)     { files.FileMove(c) }
func (a *API) FilePath(c *gin.Context)     { files.FilePath(c) }
func (a *API) FilePreview(c *gin.Context)  { files.FilePreview(c) }
func (a *API) FileRaw(c *gin.Context)      { files.FileRaw(c) }
func (a *API) FileRename(c *gin.Context)   { files.FileRename(c) }
func (a *API) FileSave(c *gin.Context)     { files.FileSave(c) }
func (a *API) FileSearch(c *gin.Context)   { files.FileSearch(c) }
func (a *API) FileServe(c *gin.Context)    { files.FileServe(c) }
func (a *API) FileStat(c *gin.Context)     { files.FileStat(c) }
func (a *API) FileTouch(c *gin.Context)    { files.FileTouch(c) }
func (a *API) Files(c *gin.Context)        { files.Files(c) }
func (a *API) Upload(c *gin.Context)       { files.Upload(c) }

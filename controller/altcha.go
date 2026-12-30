package controller

import (
	"net/http"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/service/altcha"
	"github.com/gin-gonic/gin"
)

// RequireAltchaPuzzles answers the puzzle route like a route that does not
// exist while no check is on.
func RequireAltchaPuzzles(c *gin.Context) {
	if !altcha.PuzzlesEnabled() {
		RelayNotFound(c)
		c.Abort()
	}
}

// GetAltchaChallenge answers a signed puzzle in the form ALTCHA solvers read,
// without the envelope of the other routes.
func GetAltchaChallenge(c *gin.Context) {
	puzzle, err := altcha.NewPuzzle()
	if err != nil {
		common.SysError(common.LogText("ALTCHA puzzle could not be made: %v", err))
		common.ApiErrorStatus(c, http.StatusInternalServerError, common.NewMessage("Please try again later."))
		return
	}
	c.JSON(http.StatusOK, puzzle)
}

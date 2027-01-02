package desktopapp

import (
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/tinyrange/gowin/gl"
)

var errDisplayOpenGLUnsupported = errors.New("unsupported OpenGL driver")

const (
	displayMinOpenGLMajor = 3
	displayMinOpenGLMinor = 2
)

var requiredDisplayOpenGLProcs = []string{
	"glActiveTexture",
	"glGenBuffers",
	"glDeleteBuffers",
	"glBindBuffer",
	"glBufferData",
	"glBufferSubData",
	"glGenVertexArrays",
	"glDeleteVertexArrays",
	"glBindVertexArray",
	"glVertexAttribPointer",
	"glEnableVertexAttribArray",
	"glCreateShader",
	"glShaderSource",
	"glCompileShader",
	"glGetShaderiv",
	"glGetShaderInfoLog",
	"glDeleteShader",
	"glCreateProgram",
	"glAttachShader",
	"glLinkProgram",
	"glGetProgramiv",
	"glGetProgramInfoLog",
	"glUseProgram",
	"glDeleteProgram",
	"glGetUniformLocation",
	"glGetAttribLocation",
	"glUniform1i",
	"glUniform1f",
	"glUniform2f",
	"glUniform4f",
	"glUniformMatrix4fv",
	"glDrawArrays",
}

var checkPlatformDisplayOpenGLProcsFunc = checkPlatformDisplayOpenGLProcs

func checkDisplayOpenGLSupport(api gl.OpenGL) error {
	if api == nil {
		return fmt.Errorf("%w: OpenGL context is unavailable", errDisplayOpenGLUnsupported)
	}
	version := strings.TrimSpace(api.GetString(gl.Version))
	if version == "" {
		return fmt.Errorf("%w: OpenGL version string is unavailable", errDisplayOpenGLUnsupported)
	}
	major, minor, ok := parseOpenGLVersion(version)
	if !ok {
		return fmt.Errorf("%w: unrecognized OpenGL version %q", errDisplayOpenGLUnsupported, version)
	}
	if major < displayMinOpenGLMajor || (major == displayMinOpenGLMajor && minor < displayMinOpenGLMinor) {
		return fmt.Errorf("%w: OpenGL %s is below required %d.%d", errDisplayOpenGLUnsupported, version, displayMinOpenGLMajor, displayMinOpenGLMinor)
	}
	if err := checkPlatformDisplayOpenGLProcsFunc(); err != nil {
		return err
	}
	return nil
}

func parseOpenGLVersion(version string) (major, minor int, ok bool) {
	version = strings.TrimSpace(version)
	if version == "" || strings.HasPrefix(strings.ToLower(version), "opengl es") {
		return 0, 0, false
	}
	token, _, _ := strings.Cut(version, " ")
	parts := strings.Split(token, ".")
	if len(parts) < 2 {
		return 0, 0, false
	}
	maj, err := strconv.Atoi(parts[0])
	if err != nil || maj < 0 {
		return 0, 0, false
	}
	minPart := parts[1]
	digits := 0
	for digits < len(minPart) && minPart[digits] >= '0' && minPart[digits] <= '9' {
		digits++
	}
	if digits == 0 {
		return 0, 0, false
	}
	minVal, err := strconv.Atoi(minPart[:digits])
	if err != nil || minVal < 0 {
		return 0, 0, false
	}
	return maj, minVal, true
}

func checkRequiredDisplayOpenGLProcs(resolve func(string) error) error {
	for _, name := range requiredDisplayOpenGLProcs {
		if err := resolve(name); err != nil {
			return fmt.Errorf("%w: missing OpenGL entry point %s: %w", errDisplayOpenGLUnsupported, name, err)
		}
	}
	return nil
}

package main

import (
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/zhongtait/gh-account/cmd"
	"github.com/zhongtait/gh-account/internal/terminal"
	"github.com/zhongtait/gh-account/internal/utils"
)

var (
	executeCLI            = cmd.Execute
	errorOutput io.Writer = os.Stderr
	exitProcess           = os.Exit
)

// main 是 gha 的可执行入口，负责统一输出命令错误并设置退出码。
func main() {
	if err := executeCLI(); err != nil {
		// 透传的 git/gh 已自行输出错误信息；错误未经包装时只沿用其退出码。
		if exitErr, ok := err.(*cmd.ExitError); ok {
			exitProcess(exitErr.Code)
			return
		}
		// 包装过的退出错误带有额外的上下文，照常输出，但仍沿用子进程的退出码。
		code := 1
		var wrapped *cmd.ExitError
		if errors.As(err, &wrapped) {
			code = wrapped.Code
		}
		// 脱敏错误消息中的敏感信息
		sanitized := utils.RedactSensitiveData(err.Error())
		terminal.Error(errorOutput, "%s", sanitized)
		fmt.Fprintln(errorOutput)
		exitProcess(code)
	}
}

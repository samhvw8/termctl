package term

import (
	"context"
	"os/exec"
)

// guardScript runs "$@" and kills it once its stdin reaches end of file. Only this process holds the
// pipe's write end, and the kernel closes it however this process ends (SIGKILL too), so the program
// dies with this process: macOS has no Pdeathsig. The pipe moves to fd 3 for a background reader;
// the program gets /dev/null and no fd 3. The script exits with the program's status.
const guardScript = `exec 3<&0 0</dev/null
"$@" 3<&- &
c=$!
( read _ <&3; kill $c 2>/dev/null ) >/dev/null 2>&1 &
w=$!
exec 3<&-
wait $c
s=$?
kill $w 2>/dev/null
exit $s`

// guardedCommand is exec.CommandContext for a long-running program that must not outlive this
// process (a status stream's "rex events"): it runs under /bin/sh with guardScript, its stdin a pipe
// whose write end only this process holds. Ending ctx closes that pipe, which kills the program; the
// shell is killed after WaitDelay if it is still there. Set the other fields (Env, Stdout, Stderr,
// WaitDelay) on the result as for any command, but not Stdin or Cancel.
func guardedCommand(ctx context.Context, name string, args ...string) (*exec.Cmd, error) {
	cmd := exec.CommandContext(ctx, "/bin/sh", append([]string{"-c", guardScript, "sh", name}, args...)...)
	w, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	cmd.Cancel = w.Close // the guard then kills the program, and the shell ends with it
	return cmd, nil
}

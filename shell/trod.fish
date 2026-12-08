# trod for fish: trod init fish | source

# The key runs the overlay right inside the key binding (__trod_key), so
# opening and closing it leaves the prompt untouched. Only when a step must
# run does it hand over to this function, which runs as a normal command.
#
# ctrl-c during a step cancels every running function in fish. The channel
# then stays behind, and __trod_after runs trod again, which picks the
# loop up with the step's status. A quiet check cancelled under the key
# leaves no command to run after: there, the signal runs __trod_key again,
# which finds its channel.
function trod
    switch "$argv[1]"
        case init check install version help -h --help --version
            command TROD_BIN $argv
            return
    end
    if set -q __trod_in_step
        echo "trod: a recipe is already running a step in this terminal" >&2
        return 1
    end
    set -l __tr_code
    set -l __tr_status_args
    if set -q __trod_handoff
        set -g __trod_channel $__trod_handoff
        set -e __trod_handoff
        set __tr_code 0
    else if set -q __trod_channel
        set __tr_status_args --status 130
    else
        set -g __trod_channel (__trod_make_channel); or return
    end
    set -l __tr_query $argv
    while true
        if test -z "$__tr_code"
            TROD_UI --shell fish --pid $fish_pid --channel $__trod_channel $__tr_status_args -- $__tr_query
            set __tr_code $status
            set __tr_query
        end
        contains -- $__tr_code 0 3; or break
        set -g __trod_in_step
        source $__trod_channel/step
        set -e __trod_in_step
        set __tr_status_args --status $__tr_status
        set __tr_code
    end
    __trod_cleanup $__trod_channel
    set -e __tr_status __trod_channel
end

function __trod_make_channel
    set -l runtime /tmp
    set -q TMPDIR; and set runtime $TMPDIR
    set -q XDG_RUNTIME_DIR; and set runtime $XDG_RUNTIME_DIR
    command mktemp -d $runtime/trod-channel.XXXXXX
end

function __trod_cleanup
    if test -e $argv[1]/alternate
        printf '\e[?1002l\e[?1006l\e[?25h\e[?1049l' > /dev/tty
    end
    command rm -rf -- $argv[1]
end

function __trod_after --on-event fish_postexec
    if set -q __trod_channel
        set -e __trod_in_step
        commandline -r ' trod'
        # fish 4 ignores an execute queued alone from fish_postexec.
        commandline -f repaint execute
    else if set -q __trod_cursor
        commandline -r -- "$__trod_line"
        commandline -C $__trod_cursor
        set -e __trod_line __trod_cursor
    end
end

function __trod_key
    set -l __tr_code
    set -l __tr_status_args
    if set -q __trod_key_channel[1]
        set __tr_status_args --status 130
    else
        set -g __trod_key_channel (__trod_make_channel); or return
    end
    function __trod_resume_key --on-signal INT
        __trod_key
    end
    while true
        TROD_UI --shell fish --pid $fish_pid --channel $__trod_key_channel --paste on $__tr_status_args
        set __tr_code $status
        test $__tr_code -eq 3; or break
        # ctrl-c in a check does not cancel a __trod_key that the signal ran:
        # the step is cut short and the status stays 130. One that the signal
        # interrupted carries on here once the other has finished the run.
        set -g __tr_status 130
        source $__trod_key_channel/step
        set -q __trod_key_channel[1]; or return
        set __tr_status_args --status $__tr_status
    end
    functions -e __trod_resume_key
    if test $__tr_code -eq 0
        set -g __trod_handoff $__trod_key_channel
        set -g __trod_line "$(commandline)"
        set -g __trod_cursor (commandline -C)
        commandline -r ' trod'
        commandline -f execute
    else
        __trod_cleanup $__trod_key_channel
        commandline -f repaint
    end
    set -e __trod_key_channel __tr_status
end

bind TROD_KEY __trod_key
bind -M insert TROD_KEY __trod_key

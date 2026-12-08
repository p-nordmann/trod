# trod for bash: eval "$(trod init bash)"

# The key needs READLINE_LINE, which bash has from version 4. macOS still
# ships bash 3.2.
if ((BASH_VERSINFO[0] < 4)); then
  builtin echo "trod needs bash 4 or newer, and this is bash $BASH_VERSION. On a Mac, use zsh or a newer bash from Homebrew." >&2
else

# The key runs the overlay right inside readline (__trod_key), so opening
# and closing it leaves the prompt untouched. Only when a step must run does
# it hand over to this function, which runs as a normal command.
#
# ctrl-c during a step makes bash drop every running function. The channel
# then stays behind, and __trod_after runs trod again before the next
# prompt, which picks the loop up with the step's status.
trod() {
  case ${1-} in
    init|check|install|version|help|-h|--help|--version) command TROD_BIN "$@"; return ;;
  esac
  if [[ -n ${__trod_in_step-} ]]; then
    builtin echo "trod: a recipe is already running a step in this terminal" >&2
    return 1
  fi
  local __tr_code= __tr_status= __tr_last
  if [[ -n ${__trod_history-} ]]; then
    __tr_last=$(HISTTIMEFORMAT= builtin history 1)
    if [[ $__tr_last =~ ^\ *([0-9]+) && ${BASH_REMATCH[1]} == "$__trod_history" ]]; then
      builtin history -d "$__trod_history"
    fi
    unset __trod_history
  fi
  if [[ -n ${__trod_handoff-} ]]; then
    __trod_channel=$__trod_handoff __tr_code=0
    unset __trod_handoff
  elif [[ -n ${__trod_channel-} ]]; then
    __trod_restore_int_trap
    __tr_status=130
  else
    __trod_channel=$(__trod_make_channel) || return
  fi
  while :; do
    if [[ -z $__tr_code ]]; then
      TROD_UI --shell bash --pid "$$" --channel "$__trod_channel" ${__tr_status:+--status "$__tr_status"} -- "$@"
      __tr_code=$?
      set --
    fi
    (( __tr_code == 0 || __tr_code == 3 )) || break
    __trod_step "$__trod_channel"
    __tr_status=$?
    __tr_code=
  done
  __trod_cleanup "$__trod_channel"
  unset __trod_channel
}

__trod_make_channel() {
  command mktemp -d "${XDG_RUNTIME_DIR:-${TMPDIR:-/tmp}}/trod-channel.XXXXXX"
}

__trod_cleanup() {
  if [[ -e $1/alternate ]]; then builtin printf '\e[?1002l\e[?1006l\e[?25h\e[?1049l' > /dev/tty; fi
  command rm -rf -- "$1"
}

# bash drops the running functions on ctrl-c only while nothing traps INT.
__trod_step() {
  local __tr_dir=$1 __tr_result __trod_in_step=1
  shift
  __trod_int_trap=$(trap -p INT)
  trap - INT
  builtin source "$__tr_dir/step"
  __tr_result=$?
  __trod_restore_int_trap
  return "$__tr_result"
}

# A quiet step runs one command in a subshell. With INT caught, ctrl-c ends
# only that command, and the key function goes on, keeping the typed line.
__trod_quiet_step() {
  local __tr_int_trap __tr_result
  __tr_int_trap=$(trap -p INT)
  trap : INT
  builtin source "$1/step"
  __tr_result=$?
  if [[ -n $__tr_int_trap ]]; then eval "$__tr_int_trap"; else trap - INT; fi
  return "$__tr_result"
}

__trod_restore_int_trap() {
  if [[ -n ${__trod_int_trap-} ]]; then eval "$__trod_int_trap"; fi
  unset __trod_int_trap
}

__trod_after() {
  [[ -z ${__trod_channel-} ]] || trod
}

__trod_key() {
  local __tr_code __tr_status= __tr_paste=off
  [[ $(bind -v) == *"enable-bracketed-paste on"* ]] && __tr_paste=on
  if [[ -n ${__trod_channel-} ]]; then
    __trod_restore_int_trap
    __tr_status=130
  else
    __trod_channel=$(__trod_make_channel) || return
  fi
  while :; do
    TROD_UI --shell bash --pid "$$" --channel "$__trod_channel" --paste "$__tr_paste" ${__tr_status:+--status "$__tr_status"}
    __tr_code=$?
    (( __tr_code == 3 )) || break
    __trod_quiet_step "$__trod_channel"
    __tr_status=$?
  done
  if (( __tr_code == 0 )); then
    __trod_handoff=$__trod_channel
    __trod_line=$READLINE_LINE
    __trod_point=$READLINE_POINT
    __trod_history=$HISTCMD
    READLINE_LINE=' trod'
    READLINE_POINT=${#READLINE_LINE}
    bind '"\e[9003~": "\C-m\e[9002~"'
  else
    __trod_cleanup "$__trod_channel"
    bind '"\e[9003~": ""'
  fi
  unset __trod_channel
}

__trod_restore() {
  if [[ -n ${__trod_point+x} ]]; then
    READLINE_LINE=$__trod_line
    READLINE_POINT=$__trod_point
    unset __trod_line __trod_point
  fi
}

for __tr_map in emacs vi-insert vi-command; do
  bind -m "$__tr_map" -x '"\e[9001~": __trod_key'
  bind -m "$__tr_map" -x '"\e[9002~": __trod_restore'
  bind -m "$__tr_map" '"\e[9003~": ""'
  bind -m "$__tr_map" '"TROD_KEY": "\e[9001~\e[9003~"'
done
unset __tr_map
[[ ${PROMPT_COMMAND[*]-} == *__trod_after* ]] || PROMPT_COMMAND=${PROMPT_COMMAND:+$PROMPT_COMMAND$'\n'}__trod_after
fi

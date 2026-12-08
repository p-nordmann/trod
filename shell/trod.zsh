# trod for zsh: eval "$(trod init zsh)"

# The key runs the overlay right inside zle (__trod_key), so opening and
# closing it leaves the prompt untouched. Only when a step must run does it
# hand over to this function, which runs as a normal command.
trod() {
  case ${1-} in
    init|check|install|version|help|-h|--help|--version) command TROD_BIN "$@"; return ;;
  esac
  if [[ -n ${__trod_in_step-} ]]; then
    builtin echo "trod: a recipe is already running a step in this terminal" >&2
    return 1
  fi
  local __tr_channel __tr_code= __tr_status=
  if [[ -n ${__trod_handoff-} ]]; then
    __tr_channel=$__trod_handoff __tr_code=0
    unset __trod_handoff
  else
    __tr_channel=$(__trod_make_channel) || return
  fi
  while :; do
    if [[ -z $__tr_code ]]; then
      TROD_UI --shell zsh --pid "$$" --channel "$__tr_channel" ${__tr_status:+--status} ${__tr_status:+"$__tr_status"} -- "$@"
      __tr_code=$?
      set --
    fi
    (( __tr_code == 0 || __tr_code == 3 )) || break
    if __trod_step "$__tr_channel"; then __tr_status=0; else __tr_status=$?; fi
    __tr_code=
  done
  __trod_cleanup "$__tr_channel"
}

__trod_make_channel() {
  command mktemp -d "${XDG_RUNTIME_DIR:-${TMPDIR:-/tmp}}/trod-channel.XXXXXX"
}

__trod_cleanup() {
  if [[ -e $1/alternate ]]; then builtin printf '\e[?1002l\e[?1006l\e[?25h\e[?1049l' > /dev/tty; fi
  command rm -rf -- "$1"
}

# ctrl-c ends the whole step, not just the command it interrupted: with no
# INT trap, zsh drops everything that runs, up to the always block.
__trod_step() {
  local __tr_dir=$1 __tr_result=0 __tr_localtraps=0 __trod_in_step=1
  shift
  [[ -o localtraps ]] && __tr_localtraps=1
  setopt localtraps
  trap - INT
  __trod_source_step || :
  (( __tr_localtraps )) || unsetopt localtraps
  return $__tr_result
}

# With ERR_RETURN, an interrupted step can end this function right after the
# always block, so the result goes to the caller in __tr_result.
__trod_source_step() {
  {
    builtin source "$__tr_dir/step" || __tr_result=$?
  } always {
    if (( TRY_BLOCK_INTERRUPT > 0 )); then
      TRY_BLOCK_INTERRUPT=0 TRY_BLOCK_ERROR=0
      __tr_result=130
    fi
  }
}

__trod_key() {
  local __tr_channel __tr_code __tr_status= __tr_paste=off
  [[ -n ${zle_bracketed_paste-} ]] && __tr_paste=on
  __tr_channel=$(__trod_make_channel) || return
  while :; do
    TROD_UI --shell zsh --pid "$$" --channel "$__tr_channel" --paste "$__tr_paste" ${__tr_status:+--status} ${__tr_status:+"$__tr_status"}
    __tr_code=$?
    (( __tr_code == 3 )) || break
    if __trod_step "$__tr_channel"; then __tr_status=0; else __tr_status=$?; fi
  done
  if (( __tr_code == 0 )); then
    __trod_handoff=$__tr_channel
    zle push-input
    BUFFER=' trod'
    zle accept-line
  else
    __trod_cleanup "$__tr_channel"
    zle -R
  fi
}

__trod_skip_history() {
  [[ $1 != ' trod'$'\n' ]]
}

zle -N __trod_key
autoload -Uz add-zsh-hook
add-zsh-hook zshaddhistory __trod_skip_history
bindkey -M emacs 'TROD_KEY' __trod_key
bindkey -M viins 'TROD_KEY' __trod_key
bindkey -M vicmd 'TROD_KEY' __trod_key

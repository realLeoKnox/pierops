export const factor =
  '<input autocomplete="off" type="password" inputmode="numeric" maxlength="6" aria-label="动态验证码" placeholder="动态码（如已启用）">';
export function takeCode(container) {
  const field = container.querySelector("input[type=password][inputmode=numeric]");
  const code = field.value.trim();
  field.value = "";
  return code;
}
export function replaceRequest(parent) {
  let previous;
  return () => {
    previous?.abort();
    previous = new AbortController();
    return AbortSignal.any([parent, previous.signal]);
  };
}

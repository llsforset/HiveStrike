/* 口令框。引擎为页面设了口令时，页面在任何数据显示之前先问口令。
   口令只放在这个对象的内存里：不写 localStorage，不进地址栏。页面的每一次
   请求都向它要请求头；引擎答 401 时页面请它再问一次。 */
window.makeGate = function (k) {
  "use strict";
  const { $ } = k;

  // 口令，"" 表示还没有。
  let secret = "";

  // headers 是每次请求带上的请求头；没有口令时是空的，和没有这个页面时一样。
  function headers() {
    return secret ? { Authorization: "Bearer " + secret } : {};
  }

  // asks 说一次回答是否是引擎在要口令：401 就是，不论页面手里有没有口令。
  function asks(status) {
    return status === 401;
  }

  // held 说页面手里是否已有口令：有的话，这次的 401 是它被拒了。
  function held() {
    return secret !== "";
  }

  // take 记住使用者输入的口令。
  function take(value) {
    secret = value;
  }

  function hide() {
    const box = $("#gate");
    if (!box) return;
    box.hidden = true;
    const error = $("#gate-error");
    // The words of a refusal do not stay behind a hidden box.
    if (error) { error.hidden = true; error.textContent = ""; }
  }

  // show 画出口令框，焦点落在输入框上；wrong 说口令刚才被拒了。
  function show(wrong) {
    const box = $("#gate");
    if (!box) return;
    box.hidden = false;
    const input = $("#gate-password");
    const error = $("#gate-error");
    if (error) {
      error.hidden = !wrong;
      error.textContent = wrong ? "口令不对，再试一次。" : "";
    }
    if (input) {
      input.value = "";
      input.focus();
    }
  }

  return { headers, held, asks, show, hide, take };
};

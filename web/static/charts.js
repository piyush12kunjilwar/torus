// Hover readout for the server-drawn charts: a crosshair at the nearest
// message size and every collective's value there. Without this script the
// charts and their data tables still work.
function bindCharts() {
document.querySelectorAll("[data-chart]:not([data-bound])").forEach(function (fig) {
  fig.setAttribute("data-bound", "");
  var svg = fig.querySelector("svg");
  var cross = svg.querySelector(".cross");
  var tip = fig.querySelector(".tip");
  var wrap = fig.querySelector(".chart-wrap");

  function show(rect) {
    var mid = rect.getAttribute("data-mid");
    cross.setAttribute("x1", mid);
    cross.setAttribute("x2", mid);
    cross.setAttribute("visibility", "visible");

    var parts = rect.getAttribute("data-tip").split("|");
    tip.textContent = "";
    var head = document.createElement("strong");
    head.textContent = parts[0];
    tip.appendChild(head);
    parts.slice(1).forEach(function (p) {
      var line = document.createElement("div");
      line.textContent = p;
      tip.appendChild(line);
    });
    tip.hidden = false;

    // Keep the readout on the side away from the pointer.
    var box = svg.getBoundingClientRect();
    var px = (mid / svg.viewBox.baseVal.width) * box.width;
    var w = tip.offsetWidth;
    var left = px > box.width / 2 ? px - w - 14 : px + 14;
    tip.style.left = Math.max(4, Math.min(left, wrap.clientWidth - w - 4)) + "px";
  }
  function hide() {
    cross.setAttribute("visibility", "hidden");
    tip.hidden = true;
  }
  svg.querySelectorAll(".hit").forEach(function (r) {
    r.addEventListener("pointerenter", function () { show(r); });
  });
  svg.addEventListener("pointerleave", hide);
});
}
bindCharts();
// /view draws its charts after decoding the link.
document.addEventListener("torus:rendered", bindCharts);

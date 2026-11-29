"use strict";
const filesText = (() => {
  let messages;
  return (source, values = {}) => {
    messages ??= JSON.parse(typeof document === "undefined" ? "{}" : document.body.dataset.messages || "{}");
    return (Object.hasOwn(messages, source) ? messages[source] : source).replace(/\{([a-z]+)\}/g, (placeholder, name) => values[name] ?? placeholder);
  };
})();
if (typeof module !== "undefined") module.exports = filesText;

/** The texts in the code are Vietnamese. en.json holds the English for each of them. */
export const language = /(^|; )bv_lang=en/.test(document.cookie) ? 'en' : 'vi';
export const locale = language === 'en' ? 'en-GB' : 'vi-VN';
const words = language === 'en' ? await fetch('en.json').then(r => r.json()).catch(() => ({})) : {};
document.documentElement.lang = language;

/** tr`Sửa ${name}` or tr('Đóng'). The key has {0} for the first value; "one|many" in the English goes by that value. */
export function tr(text, ...values) {
  const key = typeof text === 'string' ? text : text.reduce((all, part, i) => `${all}{${i - 1}}${part}`);
  const [one, many = one] = (words[key] ?? key).split('|');
  return (values[0] === 1 ? one : many).replace(/\{(\d)\}/g, (_, i) => values[i]);
}

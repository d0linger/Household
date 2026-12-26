'use strict';

// The lowest contrast of the two logo colors with any point behind the logo. The logo is hidden for the picture, because
// the phone header has a gradient.
async function weakestContrast(link) {
  const show = visibility => link.locator('.logo').evaluate((logo, visibility) => logo.style.setProperty('visibility', visibility), visibility);
  await show('hidden');
  const picture = (await link.screenshot({animations: 'disabled', scale: 'css'})).toString('base64');
  await show('');
  return link.evaluate(async (link, picture) => {
    const image = await createImageBitmap(new Blob([Uint8Array.from(atob(picture), char => char.charCodeAt(0))]));
    const logo = link.querySelector('.logo'), style = getComputedStyle(logo), box = logo.getBoundingClientRect(), frame = link.getBoundingClientRect();
    const canvas = new OffscreenCanvas(image.width, image.height).getContext('2d', {willReadFrequently: true});
    // The picture starts at the full pixel before the link. Take every pixel that the logo touches.
    const [x, y] = [Math.floor(box.x) - Math.floor(frame.x), Math.floor(box.y) - Math.floor(frame.y)];
    const area = [x, y, Math.ceil(box.right) - Math.floor(frame.x) - x, Math.ceil(box.bottom) - Math.floor(frame.y) - y];
    const lights = () => {
      const {data} = canvas.getImageData(...area), found = [];
      for (let i = 0; i < data.length; i += 4) {
        const [r, g, b] = [0, 1, 2].map(part => data[i + part] / 255).map(value => value <= .04045 ? value / 12.92 : ((value + .055) / 1.055) ** 2.4);
        found.push(.2126 * r + .7152 * g + .0722 * b + .05);
      }
      return found;
    };
    canvas.drawImage(image, 0, 0);
    const behind = lights();
    // Paint each color over the background itself, so that a translucent one counts as it looks. An unknown color stays
    // transparent and has no contrast.
    return Math.min(...[style.color, style.getPropertyValue('--brand-accent') || style.getPropertyValue('--accent')].map(color => {
      canvas.drawImage(image, 0, 0);
      canvas.fillStyle = 'transparent';
      canvas.fillStyle = color;
      canvas.fillRect(...area);
      return Math.min(...lights().map((own, index) => Math.max(own, behind[index]) / Math.min(own, behind[index])));
    }));
  }, picture);
}

// With each mark picked, the brand link must look like a plain background with the two shapes of that mark's tab icon on
// it. Comparing pictures notices every missing, partial, extra, covered or distorted drawing, whatever causes it.
module.exports = async function assertBrandMark(page, place, must) {
  const link = page.locator('a:has(.logo):visible');
  const matches = async mark => {
    await page.evaluate(mark => {
      const {dataset} = document.documentElement;
      if (mark) dataset.brandMark = mark; else delete dataset.brandMark;
    }, mark);
    const picture = (await link.screenshot({animations: 'disabled', scale: 'css'})).toString('base64');
    return link.evaluate(async (link, [mark, picture]) => {
      const image = await createImageBitmap(new Blob([Uint8Array.from(atob(picture), char => char.charCodeAt(0))])), {width, height} = image;
      const canvas = new OffscreenCanvas(width, height).getContext('2d', {willReadFrequently: true}), read = () => canvas.getImageData(0, 0, width, height).data;
      canvas.drawImage(image, 0, 0);
      const seen = read(), rgb = [0, 1, 2], far = 32; // The gradient of the phone header changes by up to 13 of 255 steps.

      // Draw the expected picture: the color of the corner, then both shapes where the logo is. The size in the styles
      // ignores transforms, so a scaled or turned logo does not match.
      const icon = await (await fetch(document.querySelector('link[rel="icon"]').dataset[mark])).text();
      const shapes = [...icon.matchAll(/ d="([^"]+)"/g)].map(match => match[1]);
      const logo = link.querySelector('.logo'), style = getComputedStyle(logo), box = logo.getBoundingClientRect(), frame = link.getBoundingClientRect();
      canvas.fillStyle = `rgb(${rgb.map(part => seen[part])})`;
      canvas.fillRect(0, 0, width, height);
      const scale = parseFloat(style.width) / 100;
      canvas.setTransform(scale, 0, 0, scale, box.x - Math.floor(frame.x), box.y - Math.floor(frame.y));
      const painted = [style.color, style.getPropertyValue('--brand-accent') || style.getPropertyValue('--accent')].map((color, index) => {
        const before = read();
        canvas.fillStyle = color;
        canvas.fill(new Path2D(shapes[index]));
        const after = read();
        let count = 0;
        for (let i = 0; i < after.length; i += 4) if (rgb.some(part => Math.abs(after[i + part] - before[i + part]) > far)) count++;
        return count;
      });

      // Smoothed edges differ a little, so each pixel only has to lie within the range of its neighbors in the other picture.
      const inside = (value, size) => Math.min(Math.max(value, 0), size - 1), near = [-1, 0, 1];
      const strays = (one, other) => {
        let count = 0;
        for (let y = 0; y < height; y++) for (let x = 0; x < width; x++) if (rgb.some(part => {
          const value = one[(y * width + x) * 4 + part];
          const values = near.flatMap(down => near.map(right => other[(inside(y + down, height) * width + inside(x + right, width)) * 4 + part]));
          return value < Math.min(...values) - far || value > Math.max(...values) + far;
        })) count++;
        return count;
      };
      const expected = read();
      // The smallest shape, the cat in the phone header, paints about 60 pixels.
      return Math.min(...painted) > 20 && strays(seen, expected) + strays(expected, seen) === 0;
    }, [mark || 'leaf', picture]);
  };

  const picked = await page.evaluate(() => {
    const icon = document.querySelector('link[rel="icon"]'), {brandMark} = document.documentElement.dataset;
    return icon.getAttribute('href') === icon.dataset[brandMark] && brandMark;
  });
  must(picked, 'Tab icon shows the picked logo: ' + place);
  for (const mark of ['nested', 'cat', 'leaf', 'pair', '']) must(await matches(mark), `Only the ${mark || 'default'} logo shows: ${place}`);
  must(await weakestContrast(link) >= 3, `Both logo colors have a contrast >=3:1: ${place}`);
  // The comparison itself must notice a logo that is there but not painted, or only in part.
  for (const [property, fault] of [['fill-opacity', '0'], ['clip-path', 'inset(0 25% 0 0)']]) {
    const set = value => link.locator('.logo').evaluate((logo, [property, value]) => logo.style.setProperty(property, value), [property, value]);
    await set(fault);
    must(!await matches(picked), `A logo with ${property} ${fault} is noticed: ${place}`);
    await set('');
  }
};

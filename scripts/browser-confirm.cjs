'use strict';
// Household asks binding or destructive questions in its shared in-page
// dialog (HouseholdConfirm, #confirm-dialog), never through native confirm().
// Browser checks answer it the way a person would.
const openDialog = page => page.locator('#confirm-dialog[open]');

// Waits for the question, optionally checks its title, answers it and waits
// until the dialog has closed. Returns the title that was shown.
async function answerConfirm(page, accept, expectedTitle) {
  const dialog = openDialog(page);
  await dialog.waitFor();
  const title = (await dialog.locator('#confirm-dialog-title').textContent()).trim();
  if (expectedTitle !== undefined && title !== expectedTitle) throw Error('Unexpected confirmation: ' + title);
  await dialog.locator(accept ? '#confirm-delete' : '[data-close],[data-confirm-cancel]').click();
  await dialog.waitFor({state: 'hidden'});
  return title;
}

async function confirmOpen(page) {
  return await openDialog(page).count() > 0;
}

// For checks that accept every question, like page.on('dialog', d => d.accept())
// did for native dialogs: answers each shared confirmation with its verb.
async function acceptConfirmations(context) {
  await context.addInitScript(() => {
    const accept = () => {
      const dialog = document.getElementById('confirm-dialog');
      if (dialog && dialog.open) dialog.querySelector('#confirm-delete')?.click();
    };
    new MutationObserver(accept).observe(document, {subtree: true, attributes: true, attributeFilter: ['open']});
  });
}

module.exports = {answerConfirm, confirmOpen, acceptConfirmations};

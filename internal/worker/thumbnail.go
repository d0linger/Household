package worker

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"image"
	_ "image/jpeg"
	"image/png"
	"os"

	"household/internal/audit"
	"household/internal/store"
	"household/internal/value"

	"github.com/jackc/pgx/v5"
)

func (w *Worker) thumbnail(ctx context.Context, job, lease string) error {
	ctx = audit.WithSystem(ctx, "worker")
	var aid, key, hid, mid string
	var generation int64
	err := w.Pool.QueryRow(ctx, "SELECT payload->>'attachment_id',payload->>'storage_key',household_id,module_id,module_generation FROM core.jobs WHERE id=$1 AND lease_token=$2", job, lease).Scan(&aid, &key, &hid, &mid, &generation)
	if err != nil {
		return err
	}
	if !value.ValidUUID(aid) || !value.ValidUUID(key) {
		return errors.New("invalid thumbnail job")
	}
	if err = w.financeArtifactPreflight(ctx, job, lease); err != nil {
		return w.retireObsoleteSourceJob(ctx, job, lease, err)
	}
	root, err := os.OpenRoot(w.Cfg.UploadDir)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	file, err := openSourceFile(root, key)
	if err != nil {
		return err
	}
	cfg, _, err := image.DecodeConfig(file)
	if err != nil || !sourceImageFits(cfg) {
		_ = file.Close()
		return errors.New("invalid source image")
	}
	if _, err = file.Seek(0, 0); err != nil {
		_ = file.Close()
		return err
	}
	source, _, err := image.Decode(file)
	_ = file.Close()
	if err != nil {
		return err
	}
	width, height := cfg.Width, cfg.Height
	if width > 512 || height > 512 {
		if width >= height {
			height = max(1, height*512/width)
			width = 512
		} else {
			width = max(1, width*512/height)
			height = 512
		}
	}
	preview := image.NewNRGBA(image.Rect(0, 0, width, height))
	for y := 0; y < height; y++ {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}
		for x := 0; x < width; x++ {
			preview.Set(x, y, source.At(x*cfg.Width/width, y*cfg.Height/height))
		}
	}
	var buffer bytes.Buffer
	if err = png.Encode(&buffer, preview); err != nil {
		return err
	}
	newKey := value.UUID()
	out, err := root.OpenFile(newKey, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	retained := false
	defer func() {
		if !retained {
			_ = root.Remove(newKey)
		}
	}()
	_, err = out.Write(buffer.Bytes())
	if err == nil {
		err = out.Sync()
	}
	closeErr := out.Close()
	if err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	tx, err := audit.Begin(ctx, w.Pool)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err = tx.Exec(ctx, "SELECT id FROM core.households WHERE id=$1 FOR SHARE", hid); err != nil {
		return err
	}
	var valid bool
	err = tx.QueryRow(ctx, "SELECT true FROM core.jobs j JOIN core.module_states m ON m.household_id=j.household_id AND m.module_id=j.module_id JOIN core.attachments a ON a.id=$3 AND a.household_id=j.household_id WHERE j.id=$1 AND j.lease_token=$2 AND j.lease_until>now() AND a.state='ready' AND m.state='enabled' AND m.data_generation=$4 FOR UPDATE OF j FOR SHARE OF m,a", job, lease, aid, generation).Scan(&valid)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	hash := sha256.Sum256(buffer.Bytes())
	if err = store.CheckFinanceArtifactJob(ctx, tx, job, lease); err != nil {
		return err
	}
	var existing bool
	if err = tx.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM core.attachment_derivatives WHERE attachment_id=$1 AND variant='preview')", aid).Scan(&existing); err != nil {
		return err
	}
	if existing {
		_, err = tx.Exec(ctx, "UPDATE core.jobs SET state='done',finished_at=now(),lease_until=NULL,lease_token=NULL WHERE id=$1 AND lease_token=$2", job, lease)
		if err != nil {
			return err
		}
		return tx.Commit(ctx)
	}
	derivativeID := value.UUID()
	operation, err := store.PrepareFinanceArtifactJob(ctx, tx, job, lease, "attachment_derivative", derivativeID)
	if err != nil {
		return err
	}
	tag, err := tx.Exec(ctx, "INSERT INTO core.attachment_derivatives(id,attachment_id,variant,storage_key,media_type,width,height,size_bytes,sha256) VALUES($1,$2,'preview',$3,'image/png',$4,$5,$6,$7)", derivativeID, aid, newKey, width, height, buffer.Len(), hash[:])
	if err != nil {
		return err
	}
	if err = store.CompleteFinanceArtifactJob(ctx, tx, operation); err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, "UPDATE core.jobs SET state='done',finished_at=now(),lease_until=NULL,lease_token=NULL WHERE id=$1 AND lease_token=$2", job, lease); err != nil {
		return err
	}
	// The thumbnail stays once its derivative row may be committed.
	err = audit.CommitDetached(ctx, tx)
	retained = tag.RowsAffected() == 1 && (err == nil || !audit.CommitFailed(err))
	return err
}

// sourceFileLimit bounds a stored file that the worker decodes or hands to a
// local tool; uploads and imported originals are at most 10 MiB.
const sourceFileLimit = 10 << 20

// errInvalidSourceFile reports a stored source that is not a regular file of
// 1 byte to 10 MiB.
var errInvalidSourceFile = errors.New("invalid stored source file")

// openSourceFile opens the stored file key. Anything but a regular file of 1
// byte to sourceFileLimit is refused before a decoder or tool reads it.
func openSourceFile(root *os.Root, key string) (*os.File, error) {
	file, err := root.Open(key)
	if err != nil {
		return nil, err
	}
	info, err := file.Stat()
	if err == nil && (!info.Mode().IsRegular() || info.Size() < 1 || info.Size() > sourceFileLimit) {
		err = errInvalidSourceFile
	}
	if err != nil {
		_ = file.Close()
		return nil, err
	}
	return file, nil
}

// sourceImageFits reports whether an image of cfg can be previewed: at least
// one pixel in each direction and at most 20 megapixels.
func sourceImageFits(cfg image.Config) bool {
	return cfg.Width >= 1 && cfg.Height >= 1 && int64(cfg.Width)*int64(cfg.Height) <= 20000000
}

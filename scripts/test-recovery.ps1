param([string]$BackupImage='household:local',[string]$ProjectName='')
$ErrorActionPreference='Stop'
$taskRoot=Split-Path -Parent $PSScriptRoot
# Every name, directory, password and report belongs to this run only.
$taskRun=[guid]::NewGuid().ToString('N').Substring(0,12)
$taskCleanupErrors=[Collections.Generic.List[string]]::new()
Push-Location $taskRoot
try {
  try {
    # A run-owned in-memory PostgreSQL container on the local stack's network is the only
    # source and target; the live Household database and its passwords are never used.
    $taskDirectory=Join-Path $taskRoot ".local/recovery-test/$taskRun"
    $taskSecrets=Join-Path $taskDirectory 'secrets'
    $taskUploads=Join-Path $taskDirectory 'uploads'
    New-Item -ItemType Directory -Force $taskSecrets,$taskUploads,'outputs/recovery-review' | Out-Null
    # Restrict the secret directory before any credential is written; new files inherit it.
    $taskActor=[Security.Principal.WindowsIdentity]::GetCurrent().Name
    & icacls $taskSecrets /inheritance:r /grant:r "${taskActor}:(OI)(CI)F" 'SYSTEM:(OI)(CI)F' /Q | Out-Null
    if($LASTEXITCODE -ne 0){throw 'Could not restrict fixture secret directory'}
    $taskRandom={ [Convert]::ToHexString([Security.Cryptography.RandomNumberGenerator]::GetBytes(32)) }
    $taskPostgresPassword=& $taskRandom;$taskOwnerPassword=& $taskRandom;$taskAppPassword=& $taskRandom
    $taskDatabase="household-recovery-test-db-$taskRun"
    $taskDatabaseEnv=Join-Path $taskSecrets 'postgres.env'
    [IO.File]::WriteAllLines($taskDatabaseEnv,@('POSTGRES_DB=household_restore',"POSTGRES_PASSWORD=$taskPostgresPassword"))
    # Join the network of the running Compose project; -ProjectName selects a non-default one.
    $taskCompose=@('compose');if($ProjectName){$taskCompose+=@('-p',$ProjectName)}
    $taskStackDatabase=& docker @taskCompose ps -q db
    if($LASTEXITCODE -ne 0 -or !$taskStackDatabase){throw 'The local compose.yaml stack is not running (pass -ProjectName for a non-default project)'}
    $taskNetwork=docker inspect $taskStackDatabase --format '{{range $name, $_ := .NetworkSettings.Networks}}{{$name}}{{println}}{{end}}' | Where-Object {$_} | Select-Object -First 1
    if($LASTEXITCODE -ne 0 -or !$taskNetwork){throw 'Could not resolve the local stack network'}
    $taskContainer=docker run -d --rm --name $taskDatabase --network $taskNetwork --user 70:70 --env-file $taskDatabaseEnv `
      --tmpfs '/var/lib/postgresql:rw,size=512m,uid=70,gid=70' postgres:18-alpine@sha256:ff64c9e3bdf8e2120107d3559de8db314e8305f7e38c5105903c6295876738ff
    if($LASTEXITCODE -ne 0 -or !$taskContainer){$taskContainer=$null;throw 'Recovery database container could not start'}
    $taskReady=$false
    for($taskAttempt=0;$taskAttempt -lt 60;$taskAttempt++){docker exec $taskContainer pg_isready -h 127.0.0.1 -U postgres -d household_restore | Out-Null;if($LASTEXITCODE -eq 0){$taskReady=$true;break};Start-Sleep -Seconds 1}
    if(!$taskReady){throw 'Recovery database did not become ready'}
    $taskOwner=[uri]::EscapeDataString($taskOwnerPassword)
    [IO.File]::WriteAllText((Join-Path $taskSecrets 'source_url'),"postgres://household_owner:${taskOwner}@${taskDatabase}:5432/household_fixture?sslmode=disable")
    [IO.File]::WriteAllText((Join-Path $taskSecrets 'target_url'),"postgres://household_owner:${taskOwner}@${taskDatabase}:5432/household_restore?sslmode=disable")
    foreach($taskSecretName in @('csrf','encryption','rate','restic')){[IO.File]::WriteAllText((Join-Path $taskSecrets $taskSecretName),(& $taskRandom))}
    $taskSetupEnv=Join-Path $taskSecrets 'setup.env'
    [IO.File]::WriteAllLines($taskSetupEnv,@("POSTGRES_PASSWORD=$taskPostgresPassword","HOUSEHOLD_OWNER_PASSWORD=$taskOwnerPassword","HOUSEHOLD_APP_PASSWORD=$taskAppPassword",
      "HOUSEHOLD_DATABASE_HOST=${taskDatabase}:5432",'HOUSEHOLD_DATABASE_NAME=household_fixture'))
    $taskEnvironment=Join-Path $taskDirectory 'fixture.env'
    [IO.File]::WriteAllLines($taskEnvironment,@(
      'HOUSEHOLD_ENV=development','HOUSEHOLD_ORIGIN=http://localhost:8102',
      'HOUSEHOLD_DATABASE_URL_FILE=/run/secrets/source_url','HOUSEHOLD_RESTORE_DATABASE_URL_FILE=/run/secrets/target_url',
      'HOUSEHOLD_CSRF_SECRET_FILE=/run/secrets/csrf','HOUSEHOLD_ENCRYPTION_KEY_FILE=/run/secrets/encryption',
      'HOUSEHOLD_RATE_SECRET_FILE=/run/secrets/rate','HOUSEHOLD_UPLOAD_DIR=/data/uploads',
      'HOUSEHOLD_BACKUP_WORK=/work','RESTIC_REPOSITORY=/data/backups','RESTIC_PASSWORD_FILE=/run/secrets/restic','RESTIC_CACHE_DIR=/tmp/restic-cache'))
    $taskRepoVolume="household-recovery-test-repository-$taskRun"
    $taskWorkVolume="household-recovery-test-work-$taskRun"
    $taskDockerArguments=@('run','--rm','--network',$taskNetwork,'--env-file',$taskEnvironment)
    foreach($taskSecretName in @('source_url','target_url','csrf','encryption','rate','restic')){
      $taskDockerArguments+=@('--mount',"type=bind,source=$(Join-Path $taskSecrets $taskSecretName),target=/run/secrets/$taskSecretName,readonly")
    }
    $taskDockerArguments+=@('--mount',"type=bind,source=$taskUploads,target=/data/uploads,readonly",
      '--mount',"type=volume,source=$taskRepoVolume,target=/data/backups",
      '--mount',"type=volume,source=$taskWorkVolume,target=/work",$BackupImage)
    docker exec -i $taskDatabase createdb -U postgres household_fixture
    if($LASTEXITCODE -ne 0){throw 'Fixture database already exists or could not be created; refusing to overwrite it'}
    try {
      # Create the Household roles in the disposable cluster with the image under test and
      # this run's own passwords, then hand the fixture to the owner.
      docker run --rm --network $taskNetwork --env-file $taskSetupEnv $BackupImage setup
      if($LASTEXITCODE -ne 0){throw 'Fixture database setup failed'}
      docker exec $taskDatabase psql -U postgres -v ON_ERROR_STOP=1 -c 'ALTER DATABASE household_restore OWNER TO household_owner' -c 'REVOKE ALL ON DATABASE household_restore FROM PUBLIC' -c 'GRANT CONNECT ON DATABASE household_restore TO household_app,household_owner' | Out-Null
      if($LASTEXITCODE -ne 0){throw 'Restore target preparation failed'}
      $taskRehearsalTimer=[Diagnostics.Stopwatch]::StartNew()
      & docker @taskDockerArguments migrate
      if($LASTEXITCODE -ne 0){throw 'Fixture migrations failed'}
      $taskHousehold=[guid]::NewGuid().ToString();$taskUser=[guid]::NewGuid().ToString();$taskList=[guid]::NewGuid().ToString();$taskItem=[guid]::NewGuid().ToString();$taskAttachment=[guid]::NewGuid().ToString()
      $taskProduct=[guid]::NewGuid().ToString();$taskLocation=[guid]::NewGuid().ToString();$taskLot=[guid]::NewGuid().ToString()
      $taskPack=[guid]::NewGuid().ToString();$taskStockMovement=[guid]::NewGuid().ToString();$taskStockOperation=[guid]::NewGuid().ToString();$taskStockKey=[guid]::NewGuid().ToString()
      $taskRecipe=[guid]::NewGuid().ToString()
      $taskExpenseCategory=[guid]::NewGuid().ToString();$taskExpenseEntry=[guid]::NewGuid().ToString()
      $taskExpenseOperation=[guid]::NewGuid().ToString();$taskExpenseKey=[guid]::NewGuid().ToString()
      $taskExpenseLine=[guid]::NewGuid().ToString();$taskExpenseDiscount=[guid]::NewGuid().ToString()
      $taskLivePolicy=[guid]::NewGuid().ToString();$taskRetiredPolicy=[guid]::NewGuid().ToString();$taskRetiredEntry=[guid]::NewGuid().ToString();$taskRetiredLine=[guid]::NewGuid().ToString()
      $taskPlanningBinding=[guid]::NewGuid().ToString()
      $taskPurchaseOperation=[guid]::NewGuid().ToString();$taskPurchaseReceipt=[guid]::NewGuid().ToString();$taskPurchaseKey=[guid]::NewGuid().ToString()
      $taskIngredientCatalog=[guid]::NewGuid().ToString();$taskIngredientBinding=[guid]::NewGuid().ToString()
      $taskCooking=[guid]::NewGuid().ToString();$taskCooked=[guid]::NewGuid().ToString();$taskCookingRecord=[guid]::NewGuid().ToString()
      $taskCookingPosting=[guid]::NewGuid().ToString();$taskCookingPostingKey=[guid]::NewGuid().ToString()
      $taskBatchDraft=[guid]::NewGuid().ToString();$taskBatchLine=[guid]::NewGuid().ToString();$taskBatchReceipt=[guid]::NewGuid().ToString()
      $taskBatchLot=[guid]::NewGuid().ToString();$taskBatchMovement=[guid]::NewGuid().ToString();$taskPrivateDraft=[guid]::NewGuid().ToString()
      $taskPlan=[guid]::NewGuid().ToString();$taskCopiedPlan=[guid]::NewGuid().ToString();$taskMeal=[guid]::NewGuid().ToString();$taskCopyKey=[guid]::NewGuid().ToString()
      $taskPortionMeal=[guid]::NewGuid().ToString();$taskPortionCopy=[guid]::NewGuid().ToString();$taskInactiveUser=[guid]::NewGuid().ToString()
      $taskReservationPlan=[guid]::NewGuid().ToString();$taskReservationMeal=[guid]::NewGuid().ToString();$taskReservation=[guid]::NewGuid().ToString();$taskReservationKey=[guid]::NewGuid().ToString()
      $taskOriginal=[guid]::NewGuid().ToString();$taskPreview=[guid]::NewGuid().ToString()
      # A tiny valid PNG is sufficient to exercise binary integrity and private-file metadata.
      $taskPng=[Convert]::FromBase64String('iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+jN1sAAAAASUVORK5CYII=')
      [IO.File]::WriteAllBytes((Join-Path $taskUploads $taskOriginal),$taskPng)
      [IO.File]::WriteAllBytes((Join-Path $taskUploads $taskPreview),$taskPng)
      $taskHash=[Convert]::ToHexString([Security.Cryptography.SHA256]::HashData($taskPng)).ToLowerInvariant()
      $taskRequirementFixture=[IO.File]::ReadAllText((Join-Path $taskRoot 'scripts/fixtures/financial-requirements-recovery.sql'))
      $taskSQL=@"
BEGIN;
SET ROLE household_owner;
INSERT INTO core.households(id,name) VALUES('$taskHousehold','Synthetic recovery fixture');
INSERT INTO core.users(id,username,display_name,password_hash) VALUES('$taskUser','recovery_fixture','Synthetic fixture','disabled-fixture-with-no-login');
INSERT INTO core.memberships(household_id,user_id,role) VALUES('$taskHousehold','$taskUser','admin');
INSERT INTO core.users(id,username,display_name,password_hash,disabled_at) VALUES('$taskInactiveUser','recovery_inactive','Retained inactive fixture','disabled-fixture-with-no-login',clock_timestamp());
INSERT INTO core.memberships(household_id,user_id,role,inactive_at) VALUES('$taskHousehold','$taskInactiveUser','reader',clock_timestamp());
INSERT INTO core.module_installations(module_id,schema_name,last_seen_build) VALUES('shopping','shopping','test');
INSERT INTO core.module_installations(module_id,schema_name,last_seen_build) VALUES('pantry','pantry','test');
INSERT INTO core.module_states(household_id,module_id,state) VALUES('$taskHousehold','shopping','enabled');
INSERT INTO core.module_states(household_id,module_id,state) VALUES('$taskHousehold','pantry','enabled');
INSERT INTO core.module_installations(module_id,schema_name,last_seen_build) VALUES('mealplan','mealplan','test');
INSERT INTO core.module_states(household_id,module_id,state) VALUES('$taskHousehold','mealplan','enabled');
INSERT INTO core.module_installations(module_id,schema_name,last_seen_build) VALUES('expenses','expenses','test');
INSERT INTO core.module_states(household_id,module_id,state) VALUES('$taskHousehold','expenses','enabled');
-- Owner-seeded persistence fixture only; authenticated save/post/replay has separate contracts.
INSERT INTO expenses.categories(id,household_id,name,created_by) VALUES('$taskExpenseCategory','$taskHousehold','Recovery exact allocation','$taskUser');
INSERT INTO expenses.entries(id,household_id,occurred_on,description,payee,amount_minor,kind,paid_by_membership_id,state,posted_at,created_by,version)
 VALUES('$taskExpenseEntry','$taskHousehold','2026-10-26','Synthetic exact posted expense','Recovery fixture',999999999999,'expense',NULL,'posted','2026-10-26T01:30:00Z','$taskUser',17);
INSERT INTO expenses.entry_lines(id,household_id,entry_id,category_id,amount_minor,note,position,created_by,version) VALUES
 ('$taskExpenseLine','$taskHousehold','$taskExpenseEntry','$taskExpenseCategory',1000000000000,'Recovery positive line',0,'$taskUser',3),
 ('$taskExpenseDiscount','$taskHousehold','$taskExpenseEntry','$taskExpenseCategory',-1,'Recovery explicit discount',1,'$taskUser',4);
INSERT INTO core.expense_edit_operations(id,household_id,created_by,request_key,request_hash,expenses_generation,operation,entry_id,result_version)
 VALUES('$taskExpenseOperation','$taskHousehold','$taskUser','$taskExpenseKey',decode(repeat('9a',32),'hex'),1,'post','$taskExpenseEntry',17);
-- Since Core30, owner maintenance inserts do not run the finance producer, so the live
-- entry's policy and subjects are explicit fixture rows like the retained ones below.
INSERT INTO core.financial_policies(id,household_id,module_id,module_generation,resource_type,resource_id,created_by,changed_by)
 VALUES('$taskLivePolicy','$taskHousehold','expenses',1,'entries','$taskExpenseEntry','$taskUser','$taskUser');
INSERT INTO core.financial_subjects(household_id,module_id,module_generation,resource_type,resource_id,policy_id,created_by,changed_by) VALUES
 ('$taskHousehold','expenses',1,'entries','$taskExpenseEntry','$taskLivePolicy','$taskUser','$taskUser'),
 ('$taskHousehold','expenses',1,'entry_lines','$taskExpenseLine','$taskLivePolicy','$taskUser','$taskUser'),
 ('$taskHousehold','expenses',1,'entry_lines','$taskExpenseDiscount','$taskLivePolicy','$taskUser','$taskUser');
-- Retained identity is synthetic maintenance data, without a live Expenses source.
INSERT INTO core.financial_policies(id,household_id,module_id,module_generation,resource_type,resource_id,retired_at,created_by,changed_by,version)
 VALUES('$taskRetiredPolicy','$taskHousehold','expenses',1,'entries','$taskRetiredEntry','2026-10-25T01:30:00Z','$taskUser','$taskUser',7);
INSERT INTO core.financial_subjects(household_id,module_id,module_generation,resource_type,resource_id,policy_id,retired_at,created_by,changed_by,version) VALUES
 ('$taskHousehold','expenses',1,'entries','$taskRetiredEntry','$taskRetiredPolicy','2026-10-25T01:30:00Z','$taskUser','$taskUser',2),
 ('$taskHousehold','expenses',1,'entry_lines','$taskRetiredLine','$taskRetiredPolicy','2026-10-25T01:30:00Z','$taskUser','$taskUser',3);
SET LOCAL household.fixture_household='$taskHousehold';
SET LOCAL household.fixture_actor='$taskUser';
SET LOCAL household.fixture_generation='1';
$taskRequirementFixture
INSERT INTO shopping.lists(id,household_id,name,created_by) VALUES('$taskList','$taskHousehold','Recovery verification','$taskUser');
INSERT INTO shopping.items(id,household_id,list_id,name,quantity,unit_code,created_by) VALUES('$taskItem','$taskHousehold','$taskList','Synthetic rice',2.5,'kg','$taskUser');
INSERT INTO pantry.products(id,household_id,name,unit_code,low_stock_threshold,target_stock,created_by) VALUES('$taskProduct','$taskHousehold','Recovery stock','kg',1,3,'$taskUser');
INSERT INTO pantry.products(household_id,name,unit_code,created_by) VALUES('$taskHousehold','Recovery no target','kg','$taskUser');
INSERT INTO pantry.locations(id,household_id,name,created_by) VALUES('$taskLocation','$taskHousehold','Recovery shelf','$taskUser');
INSERT INTO pantry.lots(id,household_id,product_id,location_id,received_on,opened_on,after_open_days,after_open_source,after_open_note,created_by) VALUES('$taskLot','$taskHousehold','$taskProduct','$taskLocation','2026-01-01','2026-10-24',3,'manufacturer','Synthetic package label','$taskUser');
INSERT INTO pantry.packs(id,household_id,product_id,label,quantity,unit_code,created_by) VALUES('$taskPack','$taskHousehold','$taskProduct','Recovery exact pack',500.001000,'g','$taskUser');
INSERT INTO pantry.barcodes(household_id,product_id,pack_id,code,created_by) VALUES('$taskHousehold','$taskProduct','$taskPack','00073Recovery','$taskUser');
INSERT INTO pantry.stock_movements(household_id,lot_id,quantity_delta,reason,created_by) VALUES('$taskHousehold','$taskLot',9007199254.740993,'receive','$taskUser');
INSERT INTO pantry.stock_movements(id,household_id,lot_id,quantity_delta,reason,created_by,correlation_id) VALUES('$taskStockMovement','$taskHousehold','$taskLot',-0.000001,'consume','$taskUser','$taskCookingPosting');
INSERT INTO pantry.stock_operations(id,household_id,lot_id,movement_id,kind,request_key,request_hash,snapshot,created_by) VALUES('$taskStockOperation','$taskHousehold','$taskLot','$taskStockMovement','consume','$taskStockKey',decode(repeat('ef',32),'hex'),jsonb_build_object('quantity','0.000001','stock_after','9007199254.740992','pack_label','Recovery exact pack'),'$taskUser');
INSERT INTO core.attachments(id,household_id,module_id,module_generation,resource_type,resource_id,storage_key,original_name,media_type,size_bytes,sha256,uploaded_by) VALUES('$taskAttachment','$taskHousehold','shopping',1,'items','$taskItem','$taskOriginal','fixture.png','image/png',$($taskPng.Length),decode('$taskHash','hex'),'$taskUser');
INSERT INTO core.attachment_derivatives(attachment_id,variant,storage_key,media_type,width,height,size_bytes,sha256) VALUES('$taskAttachment','preview','$taskPreview','image/png',1,1,$($taskPng.Length),decode('$taskHash','hex'));
INSERT INTO shopping.checkouts(household_id,list_id,request_hash,item_count,snapshot,created_by) VALUES('$taskHousehold','$taskList',decode(repeat('cd',32),'hex'),1,jsonb_build_object('restored_completion','once-only','quantity','9007199254.740992'),'$taskUser');
INSERT INTO recipes.recipes(id,household_id,title,base_servings,created_by) VALUES('$taskRecipe','$taskHousehold','Recovery recipe',2.500001,'$taskUser');
INSERT INTO recipes.ingredient_catalog(id,household_id,name,created_by) VALUES('$taskIngredientCatalog','$taskHousehold','Recovery rice identity','$taskUser');
INSERT INTO recipes.ingredient_aliases(household_id,catalog_id,name,created_by) VALUES('$taskHousehold','$taskIngredientCatalog','Recovery rice alias','$taskUser');
INSERT INTO core.ingredient_product_bindings(id,household_id,catalog_id,source_generation,product_id,target_generation,created_by,changed_by) VALUES('$taskIngredientBinding','$taskHousehold','$taskIngredientCatalog',1,'$taskProduct',1,'$taskUser','$taskUser');
INSERT INTO recipes.ingredients(household_id,recipe_id,name,quantity,unit_code,catalog_id,created_by) VALUES('$taskHousehold','$taskRecipe','Exact ingredient',9007199254.740993,'g','$taskIngredientCatalog','$taskUser');
INSERT INTO recipes.steps(household_id,recipe_id,instruction,position,created_by) VALUES('$taskHousehold','$taskRecipe','Synthetic preparation',1,'$taskUser');
COMMIT;
BEGIN;
SET ROLE household_owner;
INSERT INTO recipes.cooking_sessions(id,household_id,user_id,source_version_id,servings) SELECT s.id,'$taskHousehold','$taskUser',v.id,2.500001 FROM recipes.versions v CROSS JOIN (VALUES('$taskCooking'::uuid),('$taskCooked'::uuid)) s(id) WHERE v.recipe_id='$taskRecipe' AND v.revision=1;
INSERT INTO recipes.cooking_timers(household_id,session_id,name,duration_seconds,state,deadline) VALUES('$taskHousehold','$taskCooking','Persisted deadline',120,'running','2026-10-25T01:30:00Z');
INSERT INTO recipes.cooking_timers(household_id,session_id,name,duration_seconds,state,remaining_millis) VALUES('$taskHousehold','$taskCooking','Persisted pause',120,'paused',77501);
INSERT INTO recipes.cooking_records(id,household_id,session_id,user_id,source_version_id,actual_servings,cooked_on,notes) SELECT '$taskCookingRecord','$taskHousehold','$taskCooked','$taskUser',v.id,3.000001,'2026-10-24','Synthetic confirmed note' FROM recipes.versions v WHERE v.recipe_id='$taskRecipe' AND v.revision=1;
UPDATE recipes.cooking_sessions SET state='completed' WHERE id='$taskCooked';
INSERT INTO core.cooking_stock_postings(id,household_id,recipes_generation,cooking_record_id,source_version_id,pantry_generation,created_by,request_key,request_hash,decision_count,movement_count,mode)
 SELECT '$taskCookingPosting','$taskHousehold',1,'$taskCookingRecord',source_version_id,1,'$taskUser','$taskCookingPostingKey',decode(repeat('cd',32),'hex'),1,1,'stock' FROM recipes.cooking_records WHERE id='$taskCookingRecord';
INSERT INTO pantry.cooking_stock_receipts(id,household_id,snapshot)
 SELECT '$taskCookingPosting','$taskHousehold',jsonb_build_object('source',jsonb_build_object('cooking_record_id','$taskCookingRecord','source_version_id',source_version_id,'actual_servings',actual_servings::text,'title','Recovery recipe'),
 'decisions',jsonb_build_array(jsonb_build_object('name','Exact ingredient','action','consume','actual','0.000001','reason','Synthetic measured quantity'))) FROM recipes.cooking_records WHERE id='$taskCookingRecord';
INSERT INTO pantry.cooking_stock_movements(id,household_id,posting_id,lot_id,operation_id,quantity,unit_code) VALUES('$taskStockMovement','$taskHousehold','$taskCookingPosting','$taskLot','$taskStockOperation',0.000001,'kg');
INSERT INTO pantry.stock_batch_drafts(id,household_id,owner_id,generation,kind,title,payload) VALUES('$taskBatchDraft','$taskHousehold','$taskUser',1,'intake','Synthetic batch intake',jsonb_build_object('lines',jsonb_build_array(jsonb_build_object('id','$taskBatchLine','quantity','0.125001'))));
INSERT INTO pantry.stock_batch_drafts(id,household_id,owner_id,generation,kind,title,payload) VALUES('$taskPrivateDraft','$taskHousehold','$taskUser',1,'intake','Private incomplete progress',jsonb_build_object('lines',jsonb_build_array(jsonb_build_object('id',gen_random_uuid(),'quantity','1,'))));
INSERT INTO pantry.stock_batch_receipts(id,household_id,draft_id,generation,draft_version,kind,created_by,request_key,request_hash,line_count,movement_count,snapshot)
 VALUES('$taskBatchReceipt','$taskHousehold','$taskBatchDraft',1,1,'intake','$taskUser',gen_random_uuid(),decode(repeat('bc',32),'hex'),1,1,jsonb_build_object('kind','intake','lines',jsonb_build_array(jsonb_build_object('line_id','$taskBatchLine','lot_id','$taskBatchLot','counted','0.125001','unit','kg'))));
INSERT INTO pantry.lots(id,household_id,product_id,location_id,received_on,notes,created_by) VALUES('$taskBatchLot','$taskHousehold','$taskProduct','$taskLocation','2026-10-25','Synthetic separate intake lot','$taskUser');
INSERT INTO pantry.stock_movements(id,household_id,lot_id,quantity_delta,reason,created_by,correlation_id) VALUES('$taskBatchMovement','$taskHousehold','$taskBatchLot',0.125001,'receive','$taskUser','$taskBatchReceipt');
INSERT INTO pantry.stock_batch_lines(household_id,receipt_id,line_id,lot_id,movement_id,before_quantity,counted_quantity,quantity_delta,unit_code) VALUES('$taskHousehold','$taskBatchReceipt','$taskBatchLine','$taskBatchLot','$taskBatchMovement',0,0.125001,0.125001,'kg');
UPDATE pantry.stock_batch_drafts SET state='posted' WHERE id='$taskBatchDraft';
INSERT INTO mealplan.plans(id,household_id,name,starts_on,ends_on,created_by) VALUES('$taskPlan','$taskHousehold','Original planning week','2026-10-22','2026-10-28','$taskUser');
INSERT INTO mealplan.plans(id,household_id,name,starts_on,ends_on,created_by,copy_source_plan,copy_key,copy_request_hash) VALUES('$taskCopiedPlan','$taskHousehold','Independent copied week','2026-10-29','2026-11-04','$taskUser','$taskPlan','$taskCopyKey',decode(repeat('ab',32),'hex'));
INSERT INTO mealplan.meals(id,household_id,plan_id,planned_on,title,servings,kind,status,created_by) VALUES('$taskMeal','$taskHousehold','$taskCopiedPlan','2026-10-30','Frozen component meal',3.000001,'recipe','open','$taskUser');
INSERT INTO mealplan.components(household_id,meal_id,position,servings,source_recipe_id,source_version_id,source_generation,source_revision,snapshot,created_by)
 SELECT '$taskHousehold','$taskMeal',s.position,s.servings,'$taskRecipe',v.id,1,v.revision,v.snapshot,'$taskUser' FROM recipes.versions v CROSS JOIN (VALUES(0,1.500001::numeric),(1,2.500001::numeric)) s(position,servings) WHERE v.recipe_id='$taskRecipe' AND v.revision=1;
-- Persistence-only participant fixtures: actual save/copy execution is tested
-- separately against the authenticated application, not inferred from this SQL.
INSERT INTO mealplan.meals(id,household_id,plan_id,planned_on,title,servings,servings_mode,guest_count,kind,created_by)
 VALUES('$taskPortionMeal','$taskHousehold','$taskPlan','2026-10-23','Derived participant recovery',3,'participants',1,'recipe','$taskUser'),
 ('$taskPortionCopy','$taskHousehold','$taskCopiedPlan','2026-10-30','Manual participant recovery',2.500001,'manual',2,'recipe','$taskUser');
INSERT INTO mealplan.participants(household_id,meal_id,membership_id,created_by)
 SELECT '$taskHousehold',s.meal_id,m.id,'$taskUser' FROM core.memberships m CROSS JOIN (VALUES('$taskPortionMeal'::uuid),('$taskPortionCopy'::uuid)) s(meal_id)
 WHERE m.household_id='$taskHousehold' AND (s.meal_id='$taskPortionMeal' OR m.user_id='$taskInactiveUser');
INSERT INTO mealplan.components(household_id,meal_id,position,servings,servings_mode,source_recipe_id,source_version_id,source_generation,source_revision,snapshot,created_by)
 SELECT '$taskHousehold',s.meal_id,s.position,s.servings,s.mode,'$taskRecipe',v.id,1,v.revision,v.snapshot,'$taskUser' FROM recipes.versions v
 CROSS JOIN (VALUES('$taskPortionMeal'::uuid,0,3::numeric,'meal'),('$taskPortionMeal'::uuid,1,2.500001::numeric,'independent'),
 ('$taskPortionCopy'::uuid,0,2.500001::numeric,'meal'),('$taskPortionCopy'::uuid,1,1.500001::numeric,'independent')) s(meal_id,position,servings,mode)
 WHERE v.recipe_id='$taskRecipe' AND v.revision=1;
INSERT INTO core.planning_ingredient_bindings(id,household_id,mealplan_generation,plan_id,meal_id,component_id,ingredient_id,source_hash,product_id,pantry_generation,unit_code,created_by,changed_by)
 SELECT '$taskPlanningBinding','$taskHousehold',1,'$taskCopiedPlan','$taskMeal',c.id,(c.snapshot->'ingredients'->0->>'id')::uuid,sha256(convert_to(c.snapshot::text,'UTF8')),'$taskProduct',1,'kg','$taskUser','$taskUser'
 FROM mealplan.components c WHERE c.household_id='$taskHousehold' AND c.meal_id='$taskMeal' AND c.position=0;
INSERT INTO mealplan.plans(id,household_id,name,starts_on,ends_on,created_by)
 SELECT '$taskReservationPlan','$taskHousehold','Recovery reservation',(clock_timestamp() AT TIME ZONE timezone)::date+1,(clock_timestamp() AT TIME ZONE timezone)::date+1,'$taskUser' FROM core.households WHERE id='$taskHousehold';
INSERT INTO mealplan.meals(id,household_id,plan_id,planned_on,title,servings,created_by)
 SELECT '$taskReservationMeal','$taskHousehold','$taskReservationPlan',starts_on,'Recovery reserved meal',1,'$taskUser' FROM mealplan.plans WHERE id='$taskReservationPlan';
INSERT INTO core.meal_reservations(id,household_id,mealplan_generation,plan_id,meal_id,pantry_generation,source_basis,created_by,request_key,request_hash,allocation_count,expires_at)
 VALUES('$taskReservation','$taskHousehold',1,'$taskReservationPlan','$taskReservationMeal',1,mealplan.reservation_basis('$taskHousehold','$taskReservationMeal'),'$taskUser','$taskReservationKey',decode(repeat('9a',32),'hex'),1,clock_timestamp()+interval '1 hour');
INSERT INTO core.meal_reservation_allocations(household_id,reservation_id,product_id,lot_id,unit_code,quantity) VALUES('$taskHousehold','$taskReservation','$taskProduct','$taskLot','kg',0.250001);
COMMIT;
-- Separate transaction: the typed zero-purchase proof must not claim unrelated
-- Shopping effects from the earlier synthetic domain fixture.
BEGIN ISOLATION LEVEL READ COMMITTED;
SET ROLE household_owner;
INSERT INTO core.planning_ingredient_bindings(household_id,mealplan_generation,plan_id,meal_id,component_id,ingredient_id,source_hash,product_id,pantry_generation,unit_code,created_by,changed_by)
 SELECT '$taskHousehold',1,'$taskCopiedPlan','$taskMeal',c.id,(ingredient->>'id')::uuid,sha256(convert_to(c.snapshot::text,'UTF8')),'$taskProduct',1,'kg','$taskUser','$taskUser'
 FROM mealplan.components c CROSS JOIN LATERAL jsonb_array_elements(c.snapshot->'ingredients') ingredient
 WHERE c.household_id='$taskHousehold' AND c.meal_id='$taskMeal' AND NOT EXISTS(SELECT 1 FROM core.planning_ingredient_bindings b
 WHERE b.household_id=c.household_id AND b.component_id=c.id AND b.ingredient_id=(ingredient->>'id')::uuid);
INSERT INTO core.planning_purchase_operations(id,household_id,created_by,request_key,request_hash,scope_hash,mealplan_generation,pantry_generation,shopping_generation,receipt_id,kind,source_count,change_count,created_count,updated_count,removed_count)
 VALUES('$taskPurchaseOperation','$taskHousehold','$taskUser','$taskPurchaseKey',decode(repeat('82',32),'hex'),decode(repeat('83',32),'hex'),1,1,1,'$taskPurchaseReceipt','sync',2,2,0,0,0);
INSERT INTO core.planning_purchase_requirements(household_id,mealplan_generation,plan_id,meal_id,component_id,ingredient_id,source_hash,reviewed_basis_hash,binding_id,binding_version,product_id,pantry_generation,unit_code,last_sync_operation_id,created_by,changed_by)
 SELECT b.household_id,b.mealplan_generation,b.plan_id,b.meal_id,b.component_id,b.ingredient_id,b.source_hash,decode(repeat('84',32),'hex'),b.id,b.version,b.product_id,b.pantry_generation,b.unit_code,'$taskPurchaseOperation','$taskUser','$taskUser'
 FROM core.planning_ingredient_bindings b WHERE b.household_id='$taskHousehold' AND b.meal_id='$taskMeal';
INSERT INTO shopping.planning_purchase_receipts(id,household_id,operation_id,request_hash,scope_hash,mealplan_generation,pantry_generation,shopping_generation,snapshot,created_by)
 SELECT '$taskPurchaseReceipt','$taskHousehold','$taskPurchaseOperation',decode(repeat('82',32),'hex'),decode(repeat('83',32),'hex'),1,1,1,
 jsonb_build_object('sources',jsonb_agg(jsonb_build_object('requirement_id',r.id,'requirement_version',r.version::text,'component_id',r.component_id,'ingredient_id',r.ingredient_id,
 'changed',true,'item_action','none','requirement_before',NULL,'requirement_after',to_jsonb(r),'item_before',NULL,'item_after',NULL) ORDER BY r.component_id,r.ingredient_id)),'$taskUser'
 FROM core.planning_purchase_requirements r WHERE r.household_id='$taskHousehold' AND r.last_sync_operation_id='$taskPurchaseOperation';
COMMIT;
"@
      $taskSQL | docker exec -i $taskDatabase psql -U postgres -d household_fixture -v ON_ERROR_STOP=1
      if($LASTEXITCODE -ne 0){throw 'Fixture insertion failed'}
      $taskExpenseSnapshotSQL=@"
SELECT jsonb_build_object(
 'category',(SELECT to_jsonb(c) FROM expenses.categories c WHERE c.id='$taskExpenseCategory'),
 'entry',(SELECT to_jsonb(e) FROM expenses.entries e WHERE e.id='$taskExpenseEntry'),
 'lines',(SELECT jsonb_agg(to_jsonb(l) ORDER BY l.position,l.id) FROM expenses.entry_lines l WHERE l.household_id='$taskHousehold' AND l.entry_id='$taskExpenseEntry'),
 'proof',(SELECT to_jsonb(p) FROM core.expense_edit_operations p WHERE p.id='$taskExpenseOperation'),
 'policies',(SELECT jsonb_agg(to_jsonb(p) ORDER BY p.id) FROM core.financial_policies p WHERE p.household_id='$taskHousehold'),
 'subjects',(SELECT jsonb_agg(to_jsonb(s) ORDER BY s.id) FROM core.financial_subjects s WHERE s.household_id='$taskHousehold'),
 'requirement_sets',(SELECT jsonb_agg(to_jsonb(r) ORDER BY r.id) FROM core.financial_requirement_sets r WHERE r.household_id='$taskHousehold'),
 'requirement_members',(SELECT jsonb_agg(to_jsonb(r) ORDER BY r.set_id,r.subject_id) FROM core.financial_requirement_members r WHERE r.household_id='$taskHousehold'),
 'artifact_scopes',(SELECT jsonb_agg(to_jsonb(r) ORDER BY r.id) FROM core.financial_artifact_scope_versions r WHERE r.household_id='$taskHousehold')
)::text
"@
      $taskExpenseBefore=docker exec -i $taskDatabase psql -U postgres -d household_fixture -Atc $taskExpenseSnapshotSQL
      if($LASTEXITCODE -ne 0 -or !$taskExpenseBefore){throw 'Financial source snapshot unavailable'}
      $taskBackupTimer=[Diagnostics.Stopwatch]::StartNew()
      $taskBackupOutput=& docker @taskDockerArguments backup
      if($LASTEXITCODE -ne 0){throw 'Fixture encrypted backup failed'}
      $taskBackupTimer.Stop()
      $taskEvent=$taskBackupOutput | Where-Object {$_ -match '"snapshot"'} | Select-Object -Last 1 | ConvertFrom-Json
      $taskSnapshot=$taskEvent.snapshot
      if($taskSnapshot -notmatch '^[0-9a-f]{64}$'){throw 'No exact snapshot ID returned'}
      $taskRestoreTimer=[Diagnostics.Stopwatch]::StartNew()
      & docker @taskDockerArguments restore-check $taskSnapshot
      if($LASTEXITCODE -ne 0){throw 'Fixture restore or binary hash verification failed'}
      $taskRestored=docker exec -i $taskDatabase psql -U postgres -d household_restore -Atc "SELECT name||'|'||quantity::text||'|'||unit_code FROM shopping.items WHERE id='$taskItem'"
      if($LASTEXITCODE -ne 0 -or $taskRestored -ne 'Synthetic rice|2.500000|kg'){throw 'Restored domain values differ'}
      $taskStock=docker exec -i $taskDatabase psql -U postgres -d household_restore -Atc "SELECT quantity::text||'|'||movement_count FROM pantry.lot_balances WHERE lot_id='$taskLot'"
      if($LASTEXITCODE -ne 0 -or $taskStock -ne '9007199254.740992|2'){throw 'Restored stock projection was lost or counted twice'}
      $taskTarget=docker exec -i $taskDatabase psql -U postgres -d household_restore -Atc "SELECT low_stock_threshold::text||'|'||target_stock::text||'|'||pantry.replenishment_ready()::text||'|'||(SELECT target_stock IS NULL FROM pantry.products WHERE household_id='$taskHousehold' AND name='Recovery no target')::text FROM pantry.products WHERE id='$taskProduct'"
      if($LASTEXITCODE -ne 0 -or $taskTarget -ne '1.000000|3.000000|true|true'){throw 'Restored minimum, target, unknown target or target readiness differs'}
      $taskPantryDaily=docker exec -i $taskDatabase psql -U postgres -d household_restore -Atc "SELECT p.quantity::text||'|'||b.code||'|'||(l.opened_on+l.after_open_days)::text||'|'||l.after_open_source||'|'||(o.snapshot->>'quantity')||'|'||(o.snapshot->>'stock_after') FROM pantry.stock_operations o JOIN pantry.lots l ON l.id=o.lot_id JOIN pantry.packs p ON p.product_id=l.product_id JOIN pantry.barcodes b ON b.pack_id=p.id WHERE o.id='$taskStockOperation'"
      if($LASTEXITCODE -ne 0 -or $taskPantryDaily -ne '500.001000|00073Recovery|2026-10-27|manufacturer|0.000001|9007199254.740992'){throw 'Restored pack, leading-zero barcode, opening hint or durable stock receipt differs'}
      $taskStockDuplicate=docker exec -i $taskDatabase psql -U postgres -d household_restore -Atc "WITH attempted AS (INSERT INTO pantry.stock_operations(household_id,lot_id,movement_id,kind,request_key,request_hash,snapshot,created_by) SELECT household_id,lot_id,movement_id,kind,request_key,request_hash,snapshot,created_by FROM pantry.stock_operations WHERE id='$taskStockOperation' ON CONFLICT(household_id,created_by,request_key) DO NOTHING RETURNING id) SELECT count(*) FROM attempted"
      if($LASTEXITCODE -ne 0 -or $taskStockDuplicate -ne '0'){throw 'Restored durable stock-operation uniqueness failed'}
      $taskCheckout=docker exec -i $taskDatabase psql -U postgres -d household_restore -Atc "SELECT (snapshot->>'restored_completion')||'|'||(snapshot->>'quantity')||'|'||item_count::text FROM shopping.checkouts WHERE list_id='$taskList'"
      if($LASTEXITCODE -ne 0 -or $taskCheckout -ne 'once-only|9007199254.740992|1'){throw 'Restored durable completion differs'}
      $taskRecipeBefore=docker exec -i $taskDatabase psql -U postgres -d household_restore -Atc "SELECT count(*)::text||'|'||min(snapshot->'ingredients'->0->>'quantity') FROM recipes.versions WHERE recipe_id='$taskRecipe'"
      if($LASTEXITCODE -ne 0 -or $taskRecipeBefore -ne '1|9007199254.740993'){throw 'Restored recipe version lost exact history'}
      $taskIngredientIdentity=docker exec -i $taskDatabase psql -U postgres -d household_restore -Atc "SELECT c.name||'|'||a.name||'|'||i.catalog_label||'|'||b.version::text||'|'||b.source_generation::text||'|'||b.target_generation::text||'|'||(b.product_id='$taskProduct')::text||'|'||(v.snapshot->'ingredients'->0->>'catalog_id'='$taskIngredientCatalog')::text FROM recipes.ingredient_catalog c JOIN recipes.ingredient_aliases a ON a.catalog_id=c.id JOIN recipes.ingredients i ON i.catalog_id=c.id JOIN core.ingredient_product_bindings b ON b.catalog_id=c.id JOIN recipes.versions v ON v.recipe_id=i.recipe_id AND v.revision=1 WHERE c.id='$taskIngredientCatalog'"
      if($LASTEXITCODE -ne 0 -or $taskIngredientIdentity -ne 'Recovery rice identity|Recovery rice alias|Recovery rice identity|1|1|1|true|true'){throw 'Restored catalogue, alias, captured label, generation-bound binding or source snapshot differs'}
      $taskCookingBefore=docker exec -i $taskDatabase psql -U postgres -d household_restore -Atc "SELECT count(*)::text||'|'||count(*) FILTER(WHERE state='running' AND deadline='2026-10-25T01:30:00Z')::text||'|'||count(*) FILTER(WHERE state='paused' AND remaining_millis=77501)::text FROM recipes.cooking_timers WHERE session_id='$taskCooking'"
      if($LASTEXITCODE -ne 0 -or $taskCookingBefore -ne '2|1|1'){throw 'Restored timer deadline or paused milliseconds changed'}
      $taskCookingResult=docker exec -i $taskDatabase psql -U postgres -d household_restore -Atc "SELECT s.state||'|'||r.actual_servings::text||'|'||r.notes||'|'||v.revision::text FROM recipes.cooking_records r JOIN recipes.cooking_sessions s ON s.id=r.session_id JOIN recipes.versions v ON v.id=r.source_version_id WHERE r.id='$taskCookingRecord'"
      if($LASTEXITCODE -ne 0 -or $taskCookingResult -ne 'completed|3.000001|Synthetic confirmed note|1'){throw 'Restored immutable cooking result differs'}
      $taskCookingDuplicate=docker exec -i $taskDatabase psql -U postgres -d household_restore -Atc "WITH attempted AS (INSERT INTO recipes.cooking_records(household_id,session_id,user_id,source_version_id,actual_servings,cooked_on) SELECT household_id,session_id,user_id,source_version_id,actual_servings,cooked_on FROM recipes.cooking_records WHERE id='$taskCookingRecord' ON CONFLICT(household_id,session_id) DO NOTHING RETURNING id) SELECT count(*) FROM attempted"
      if($LASTEXITCODE -ne 0 -or $taskCookingDuplicate -ne '0'){throw 'Restored completion uniqueness failed'}
      $taskCookingPostingResult=docker exec -i $taskDatabase psql -U postgres -d household_restore -Atc "SELECT p.mode||'|'||p.movement_count::text||'|'||m.quantity::text||'|'||(r.snapshot->'source'->>'actual_servings')||'|'||(r.snapshot->'decisions'->0->>'actual')||'|'||(p.cooking_record_id='$taskCookingRecord')::text FROM core.cooking_stock_postings p JOIN pantry.cooking_stock_receipts r ON r.id=p.id JOIN pantry.cooking_stock_movements m ON m.posting_id=p.id WHERE p.id='$taskCookingPosting'"
      if($LASTEXITCODE -ne 0 -or $taskCookingPostingResult -ne 'stock|1|0.000001|3.000001|0.000001|true'){throw 'Restored cooking stock proof, receipt or exact movement differs'}
      $taskCookingPostingDuplicate=docker exec -i $taskDatabase psql -U postgres -d household_restore -Atc "WITH attempted AS (INSERT INTO core.cooking_stock_postings(household_id,recipes_generation,cooking_record_id,source_version_id,pantry_generation,created_by,request_key,request_hash,decision_count,movement_count,mode) SELECT household_id,recipes_generation,cooking_record_id,source_version_id,pantry_generation,created_by,gen_random_uuid(),request_hash,decision_count,movement_count,mode FROM core.cooking_stock_postings WHERE id='$taskCookingPosting' ON CONFLICT(household_id,recipes_generation,cooking_record_id) DO NOTHING RETURNING id) SELECT count(*) FROM attempted"
      if($LASTEXITCODE -ne 0 -or $taskCookingPostingDuplicate -ne '0'){throw 'Restored permanent cooking-stock uniqueness failed'}
      $taskPantryBatch=docker exec -i $taskDatabase psql -U postgres -d household_restore -Atc "SELECT d.state||'|'||r.kind||'|'||r.line_count::text||'|'||r.movement_count::text||'|'||l.counted_quantity::text||'|'||m.quantity_delta::text||'|'||b.quantity::text FROM pantry.stock_batch_receipts r JOIN pantry.stock_batch_drafts d ON d.id=r.draft_id JOIN pantry.stock_batch_lines l ON l.receipt_id=r.id JOIN pantry.stock_movements m ON m.id=l.movement_id JOIN pantry.lot_balances b ON b.lot_id=l.lot_id WHERE r.id='$taskBatchReceipt'"
      if($LASTEXITCODE -ne 0 -or $taskPantryBatch -ne 'posted|intake|1|1|0.125001|0.125001|0.125001'){throw 'Restored intake draft, receipt, journal or projection differs'}
      $taskPantryDraft=docker exec -i $taskDatabase psql -U postgres -d household_restore -Atc "SELECT state||'|'||version::text||'|'||(payload->'lines'->0->>'quantity')||'|'||(owner_id='$taskUser')::text FROM pantry.stock_batch_drafts WHERE id='$taskPrivateDraft'"
      if($LASTEXITCODE -ne 0 -or $taskPantryDraft -ne 'active|1|1,|true'){throw 'Restored private incomplete draft differs'}
      $taskPantryBatchDuplicate=docker exec -i $taskDatabase psql -U postgres -d household_restore -Atc "SELECT count(*) FROM pg_constraint WHERE conrelid='pantry.stock_batch_receipts'::regclass AND contype='u' AND pg_get_constraintdef(oid)='UNIQUE (household_id, draft_id)'"
      if($LASTEXITCODE -ne 0 -or $taskPantryBatchDuplicate -ne '1'){throw 'Restored durable same-draft uniqueness constraint missing'}
      $taskPantryBatchIndexes=docker exec -i $taskDatabase psql -U postgres -d household_restore -Atc "SELECT count(*) FROM pg_indexes WHERE schemaname='pantry' AND indexname IN('pantry_inventory_page','pantry_batch_lot_history','pantry_batch_owner')"
      if($LASTEXITCODE -ne 0 -or $taskPantryBatchIndexes -ne '3'){throw 'Restored batch query indexes missing'}
      docker exec -i $taskDatabase psql -U postgres -d household_restore -v ON_ERROR_STOP=1 -c "BEGIN; SET ROLE household_owner; UPDATE recipes.recipes SET title='After restore',version=version+1 WHERE id='$taskRecipe'; UPDATE recipes.ingredients SET quantity=9007199254.740992 WHERE recipe_id='$taskRecipe'; COMMIT;"
      if($LASTEXITCODE -ne 0){throw 'Recipe edit after restore failed'}
      $taskRecipeAfter=docker exec -i $taskDatabase psql -U postgres -d household_restore -Atc "SELECT count(*)::text||'|'||max(snapshot->'ingredients'->0->>'quantity') FILTER(WHERE revision=1)||'|'||max(snapshot->'ingredients'->0->>'quantity') FILTER(WHERE revision=2) FROM recipes.versions WHERE recipe_id='$taskRecipe'"
      if($LASTEXITCODE -ne 0 -or $taskRecipeAfter -ne '2|9007199254.740993|9007199254.740992'){throw 'Recipe history after restore was overwritten or not appended once'}
      $taskPlanning=docker exec -i $taskDatabase psql -U postgres -d household_restore -Atc "SELECT count(*)::text||'|'||min(c.servings)::text||'|'||max(c.servings)::text||'|'||min(c.snapshot->'ingredients'->0->>'quantity')||'|'||bool_and(c.source_revision=1 AND m.status='open' AND p.copy_source_plan='$taskPlan' AND p.copy_key='$taskCopyKey' AND p.copy_request_hash=decode(repeat('ab',32),'hex'))::text FROM mealplan.components c JOIN mealplan.meals m ON m.id=c.meal_id JOIN mealplan.plans p ON p.id=m.plan_id WHERE m.id='$taskMeal'"
      if($LASTEXITCODE -ne 0 -or $taskPlanning -ne '2|1.500001|2.500001|9007199254.740993|true'){throw 'Restored plan lost component portions, frozen source or durable copy provenance'}
      $taskParticipants=docker exec -i $taskDatabase psql -U postgres -d household_restore -Atc "SELECT string_agg(s.detail,'|' ORDER BY s.mode),core.planning_participants_ready(),core.audit_ready() FROM (SELECT m.servings_mode mode,m.servings_mode||':'||m.servings::text||':'||m.guest_count::text||':'||(SELECT count(*) FROM mealplan.participants p WHERE p.meal_id=m.id)::text||':'||(SELECT count(*) FROM mealplan.participants p JOIN core.memberships r ON r.id=p.membership_id JOIN core.users u ON u.id=r.user_id WHERE p.meal_id=m.id AND r.inactive_at IS NOT NULL AND u.disabled_at IS NOT NULL)::text||':'||(SELECT servings::text FROM mealplan.components c WHERE c.meal_id=m.id AND c.servings_mode='meal')||':'||(SELECT servings::text FROM mealplan.components c WHERE c.meal_id=m.id AND c.servings_mode='independent') detail FROM mealplan.meals m WHERE m.id IN('$taskPortionMeal','$taskPortionCopy')) s"
      if($LASTEXITCODE -ne 0 -or $taskParticipants -ne 'manual:2.500001:2:1:1:2.500001:1.500001|participants:3.000000:1:2:1:3.000000:2.500001|t|t'){throw 'Restored participant roster, inactive identity, guests, exact effective portions or readiness differs'}
      $taskParticipantIdentities=docker exec -i $taskDatabase psql -U postgres -d household_restore -Atc "SELECT count(*)::text||'|'||count(DISTINCT id)::text||'|'||bool_and(household_id='$taskHousehold')::text FROM mealplan.participants WHERE meal_id IN('$taskPortionMeal','$taskPortionCopy')"
      if($LASTEXITCODE -ne 0 -or $taskParticipantIdentities -ne '3|3|true'){throw 'Restored participant rows lost independent identities or household scope'}
      $taskPlanningDuplicate=docker exec -i $taskDatabase psql -U postgres -d household_restore -Atc "WITH attempted AS (INSERT INTO mealplan.plans(household_id,name,starts_on,ends_on,created_by,copy_source_plan,copy_key,copy_request_hash) VALUES('$taskHousehold','Repeated copy','2026-10-29','2026-11-04','$taskUser','$taskPlan','$taskCopyKey',decode(repeat('ab',32),'hex')) ON CONFLICT(household_id,created_by,copy_source_plan,copy_key) DO NOTHING RETURNING id) SELECT count(*) FROM attempted"
      if($LASTEXITCODE -ne 0 -or $taskPlanningDuplicate -ne '0'){throw 'Restored durable week-copy uniqueness failed'}
      $taskReservationResult=docker exec -i $taskDatabase psql -U postgres -d household_restore -Atc "SELECT r.revision::text||'|'||r.version::text||'|'||a.quantity::text||'|'||(r.state='active' AND r.expires_at>clock_timestamp())::text||'|'||(r.request_key='$taskReservationKey' AND r.request_hash=decode(repeat('9a',32),'hex') AND r.source_basis=mealplan.reservation_basis(r.household_id,r.meal_id))::text||'|'||core.meal_reservations_ready()::text FROM core.meal_reservations r JOIN core.meal_reservation_allocations a ON a.household_id=r.household_id AND a.reservation_id=r.id WHERE r.id='$taskReservation'"
      if($LASTEXITCODE -ne 0 -or $taskReservationResult -ne '1|1|0.250001|true|true|true'){throw 'Restored reservation lost exact amount, monotone revision, immutable operation identity or readiness'}
      $taskPlanningBindingResult=docker exec -i $taskDatabase psql -U postgres -d household_restore -Atc "SELECT b.version::text||'|'||(b.source_hash=sha256(convert_to(c.snapshot::text,'UTF8')))::text||'|'||(b.ingredient_id=(c.snapshot->'ingredients'->0->>'id')::uuid)::text||'|'||(b.product_id='$taskProduct' AND b.mealplan_generation=1 AND b.pantry_generation=1 AND b.unit_code='kg')::text||'|'||core.planning_bindings_ready()::text FROM core.planning_ingredient_bindings b JOIN mealplan.components c ON c.household_id=b.household_id AND c.id=b.component_id WHERE b.household_id='$taskHousehold' AND b.id='$taskPlanningBinding'"
      if($LASTEXITCODE -ne 0 -or $taskPlanningBindingResult -ne '1|true|true|true|true'){throw 'Restored plan mapping lost its version, frozen source identity, current product/unit or readiness'}
      $taskPurchaseResult=docker exec -i $taskDatabase psql -U postgres -d household_restore -Atc "SELECT count(*)::text||'|'||bool_and(r.active AND r.pending_quantity=0 AND r.procurement_disposition='none' AND r.item_id IS NULL AND r.version=1)::text||'|'||bool_and(r.source_hash=sha256(convert_to(c.snapshot::text,'UTF8')) AND r.reviewed_basis_hash=decode(repeat('84',32),'hex') AND r.binding_id=b.id AND r.binding_version=b.version)::text||'|'||core.planning_purchases_ready()::text FROM core.planning_purchase_requirements r JOIN mealplan.components c ON c.household_id=r.household_id AND c.id=r.component_id JOIN core.planning_ingredient_bindings b ON b.household_id=r.household_id AND b.component_id=r.component_id AND b.ingredient_id=r.ingredient_id WHERE r.household_id='$taskHousehold' AND r.last_sync_operation_id='$taskPurchaseOperation'"
      if($LASTEXITCODE -ne 0 -or $taskPurchaseResult -ne '2|true|true|true'){throw 'Restored active zero-purchase scope lost source, mapping, exact amount or readiness'}
      $taskPurchaseDetailCheck=@"
SELECT count(*)=2 AND count(DISTINCT r.id)=2 AND count(DISTINCT (r.component_id,r.ingredient_id))=2
 AND coalesce(bool_and(coalesce(r.last_sync_operation_id=p.id AND entry->'requirement_after'=to_jsonb(r)
 AND entry->>'requirement_version'=r.version::text AND entry->>'item_action'='none' AND entry->'changed'='true'::jsonb
 AND entry->'requirement_before'='null'::jsonb AND entry->'item_before'='null'::jsonb AND entry->'item_after'='null'::jsonb,false)),false)
 FROM jsonb_array_elements(payload.snapshot->'sources') entry LEFT JOIN core.planning_purchase_requirements r
 ON r.household_id=p.household_id AND r.id=(entry->>'requirement_id')::uuid
 AND r.component_id=(entry->>'component_id')::uuid AND r.ingredient_id=(entry->>'ingredient_id')::uuid
"@
      $taskPurchaseProof=docker exec -i $taskDatabase psql -U postgres -d household_restore -Atc "SELECT (p.request_key='$taskPurchaseKey' AND p.request_hash=decode(repeat('82',32),'hex') AND p.scope_hash=decode(repeat('83',32),'hex') AND p.receipt_id='$taskPurchaseReceipt' AND p.source_count=2 AND p.change_count=2 AND p.created_count=0 AND p.updated_count=0 AND p.removed_count=0 AND d.id=p.receipt_id AND d.request_hash=p.request_hash AND d.scope_hash=p.scope_hash AND d.created_by=p.created_by AND d.mealplan_generation=p.mealplan_generation AND d.pantry_generation=p.pantry_generation AND d.shopping_generation=p.shopping_generation)::text||'|'||jsonb_array_length(d.snapshot->'sources')::text||'|'||($taskPurchaseDetailCheck)::text FROM core.planning_purchase_operations p JOIN shopping.planning_purchase_receipts d ON d.household_id=p.household_id AND d.operation_id=p.id CROSS JOIN LATERAL (SELECT d.snapshot) payload WHERE p.id='$taskPurchaseOperation'"
      if($LASTEXITCODE -ne 0 -or $taskPurchaseProof -ne 'true|2|true'){throw 'Restored permanent request proof or exact complete detail receipt differs'}
      # Read-only adversarial projections prove the completeness predicate rejects
      # duplicate and unknown source identities without changing restored data.
      $taskPurchaseDetailValidation=docker exec -i $taskDatabase psql -U postgres -d household_restore -Atc "SELECT string_agg(payload.kind||':'||($taskPurchaseDetailCheck)::text,'|' ORDER BY payload.kind) FROM core.planning_purchase_operations p JOIN shopping.planning_purchase_receipts d ON d.household_id=p.household_id AND d.operation_id=p.id CROSS JOIN LATERAL (VALUES ('actual',d.snapshot),('duplicate',jsonb_set(d.snapshot,'{sources}',jsonb_build_array(d.snapshot->'sources'->0,d.snapshot->'sources'->0))),('unknown',jsonb_set(d.snapshot,'{sources,0,requirement_id}',to_jsonb(gen_random_uuid()::text)))) payload(kind,snapshot) WHERE p.id='$taskPurchaseOperation'"
      if($LASTEXITCODE -ne 0 -or $taskPurchaseDetailValidation -ne 'actual:true|duplicate:false|unknown:false'){throw 'Purchase detail verification accepted a duplicate or missing restored source'}
      $taskPurchaseDuplicate=docker exec -i $taskDatabase psql -U postgres -d household_restore -Atc "WITH attempt AS (INSERT INTO core.planning_purchase_operations(household_id,created_by,request_key,request_hash,scope_hash,mealplan_generation,pantry_generation,shopping_generation,receipt_id,kind,source_count,change_count,created_count,updated_count,removed_count) SELECT household_id,created_by,request_key,request_hash,scope_hash,mealplan_generation,pantry_generation,shopping_generation,gen_random_uuid(),kind,source_count,change_count,created_count,updated_count,removed_count FROM core.planning_purchase_operations WHERE id='$taskPurchaseOperation' ON CONFLICT(household_id,created_by,request_key) DO NOTHING RETURNING id) SELECT count(*) FROM attempt"
      if($LASTEXITCODE -ne 0 -or $taskPurchaseDuplicate -ne '0'){throw 'Restored durable purchase request key allowed a duplicate proof'}
      $taskExpenseResult=docker exec -i $taskDatabase psql -U postgres -d household_restore -Atc "SELECT e.amount_minor::text||'|'||e.version::text||'|'||(e.kind='expense' AND e.state='posted' AND e.paid_by_membership_id IS NULL AND e.occurred_on='2026-10-26' AND e.posted_at='2026-10-26T01:30:00Z')::text||'|'||string_agg(l.amount_minor::text||':'||l.version::text||':'||l.position::text,',' ORDER BY l.position,l.id)||'|'||(sum(l.amount_minor)=e.amount_minor AND bool_and(l.category_id='$taskExpenseCategory' AND l.created_by='$taskUser'))::text||'|'||expenses.editing_ready()::text||'|'||core.expense_editing_ready()::text FROM expenses.entries e JOIN expenses.entry_lines l ON l.household_id=e.household_id AND l.entry_id=e.id WHERE e.household_id='$taskHousehold' AND e.id='$taskExpenseEntry' GROUP BY e.id"
      if($LASTEXITCODE -ne 0 -or $taskExpenseResult -ne '999999999999|17|true|1000000000000:3:0,-1:4:1|true|true|true'){throw 'Restored expense lost exact signed allocation, order, versions, unknown payer or readiness'}
      $taskExpenseProof=docker exec -i $taskDatabase psql -U postgres -d household_restore -Atc "SELECT (household_id='$taskHousehold' AND created_by='$taskUser' AND request_key='$taskExpenseKey' AND request_hash=decode(repeat('9a',32),'hex') AND expenses_generation=1 AND operation='post' AND entry_id='$taskExpenseEntry' AND result_version=17 AND version=1)::text FROM core.expense_edit_operations WHERE id='$taskExpenseOperation'"
      if($LASTEXITCODE -ne 0 -or $taskExpenseProof -ne 'true'){throw 'Restored minimal financial operation proof differs'}
      $taskExpenseDuplicate=docker exec -i $taskDatabase psql -U postgres -d household_restore -qAt -c 'BEGIN' -c "SET LOCAL household.audit_kind='user'" -c "SET LOCAL household.audit_user='$taskUser'" -c "SET LOCAL household.audit_household='$taskHousehold'" -c "WITH attempt AS (INSERT INTO core.expense_edit_operations(household_id,created_by,request_key,request_hash,expenses_generation,operation,entry_id,result_version) SELECT household_id,created_by,request_key,request_hash,expenses_generation+1,'save',entry_id,result_version FROM core.expense_edit_operations WHERE id='$taskExpenseOperation' ON CONFLICT(household_id,created_by,request_key) DO NOTHING RETURNING id) SELECT count(*) FROM attempt" -c 'ROLLBACK'
      if($LASTEXITCODE -ne 0 -or $taskExpenseDuplicate -ne '0'){throw 'Restored durable financial key allowed duplication across action/generation'}
      $taskFinancialBindings=docker exec -i $taskDatabase psql -U postgres -d household_restore -Atc "SELECT (SELECT count(*) FROM core.financial_policies WHERE household_id='$taskHousehold')::text||'|'||(SELECT count(*) FROM core.financial_subjects WHERE household_id='$taskHousehold')::text||'|'||(SELECT count(*) FROM core.financial_policies WHERE household_id='$taskHousehold' AND retired_at IS NOT NULL)::text||'|'||(SELECT count(*) FROM core.financial_subjects WHERE household_id='$taskHousehold' AND retired_at IS NOT NULL)::text||'|'||(core.financial_foundation_ready() AND expenses.financial_bindings_ready() AND (SELECT bool_and(access_mode='household' AND responsible_membership_id IS NULL AND module_generation=1) FROM core.financial_policies WHERE household_id='$taskHousehold'))::text"
      if($LASTEXITCODE -ne 0 -or $taskFinancialBindings -ne '2|5|1|2|true'){throw 'Restored financial policy identities, tombstones or rollout readiness differ'}
      $taskFinancialRequirementsSQL=@"
SELECT (SELECT count(*) FROM core.financial_requirement_sets WHERE household_id='$taskHousehold')::text||'|'||
 (SELECT count(*) FROM core.financial_requirement_members WHERE household_id='$taskHousehold')::text||'|'||
 (SELECT count(*) FROM core.financial_artifact_scope_versions WHERE household_id='$taskHousehold')::text||'|'||
 (core.financial_requirements_ready()
 AND (SELECT count(DISTINCT artifact_kind) FROM core.financial_artifact_scope_versions WHERE household_id='$taskHousehold')=7
 AND EXISTS(SELECT 1 FROM core.financial_artifact_scope_versions WHERE household_id='$taskHousehold' AND artifact_kind='audit' AND audit_id=9007199254740993)
 AND EXISTS(SELECT 1 FROM core.financial_artifact_scope_versions WHERE household_id='$taskHousehold' AND artifact_kind='import_row' AND row_number=501)
 AND EXISTS(SELECT 1 FROM core.financial_artifact_scope_versions WHERE household_id='$taskHousehold' AND artifact_kind='attachment' AND revision=2 AND previous_id='fe260000-0000-4000-8000-000000000021' AND created_at='1999-01-01T00:00:00Z')
 AND (SELECT count(*) FROM core.financial_requirement_members m JOIN core.financial_subjects s ON s.household_id=m.household_id AND s.id=m.subject_id AND s.policy_id=m.policy_id WHERE m.household_id='$taskHousehold' AND s.retired_at IS NOT NULL)=1)::text
"@
      $taskFinancialRequirements=docker exec -i $taskDatabase psql -U postgres -d household_restore -Atc $taskFinancialRequirementsSQL
      if($LASTEXITCODE -ne 0 -or $taskFinancialRequirements -ne '3|2|8|true'){throw 'Restored financial original requirements, typed scope keys or revisions differ'}
      $taskExpenseAfter=docker exec -i $taskDatabase psql -U postgres -d household_restore -Atc $taskExpenseSnapshotSQL
      if($LASTEXITCODE -ne 0 -or $taskExpenseBefore -cne $taskExpenseAfter){throw 'Financial logical snapshot differs after restore or duplicate attempt'}
      # The automatic path: no explicit target, setup credentials present. restore-check creates
      # its own household_restore_auto_* database on the fixture server, restores into it and drops it.
      $taskAutoEnvironment=Join-Path $taskDirectory 'fixture-automatic.env'
      [IO.File]::WriteAllLines($taskAutoEnvironment,@((Get-Content -LiteralPath $taskEnvironment) | Where-Object {$_ -notlike 'HOUSEHOLD_RESTORE_DATABASE_URL_FILE=*'}))
      $taskAutoSecrets=Join-Path $taskSecrets 'automatic.env'
      [IO.File]::WriteAllLines($taskAutoSecrets,@("POSTGRES_PASSWORD=$taskPostgresPassword","HOUSEHOLD_OWNER_PASSWORD=$taskOwnerPassword","HOUSEHOLD_APP_PASSWORD=$taskAppPassword"))
      # Build the arguments without the target_url mount, and clear both explicit restore
      # settings so no image default can select household_restore again.
      $taskAutoArguments=[Collections.Generic.List[string]]::new()
      for($taskIndex=0;$taskIndex -lt $taskDockerArguments.Count-1;$taskIndex++){
        if($taskDockerArguments[$taskIndex] -eq '--mount' -and $taskDockerArguments[$taskIndex+1] -like '*target=/run/secrets/target_url*'){$taskIndex++;continue}
        $taskAutoArguments.Add($taskDockerArguments[$taskIndex])
      }
      # Swap the value after --env-file, wherever the base arguments place it.
      $taskEnvironmentIndex=$taskAutoArguments.IndexOf('--env-file')+1
      if($taskEnvironmentIndex -lt 1 -or $taskAutoArguments[$taskEnvironmentIndex] -ne $taskEnvironment){throw 'Fixture environment argument not found'}
      $taskAutoArguments[$taskEnvironmentIndex]=$taskAutoEnvironment
      $taskAutoArguments.AddRange([string[]]@('--env-file',$taskAutoSecrets,'-e','HOUSEHOLD_RESTORE_DATABASE_URL=','-e','HOUSEHOLD_RESTORE_DATABASE_URL_FILE=',$BackupImage))
      & docker @taskAutoArguments restore-check $taskSnapshot
      if($LASTEXITCODE -ne 0){throw 'Automatic restore-check without an explicit target failed'}
      # The fixed target still holds the edit made after the explicit restore: the
      # automatic check restored into its own database, not into household_restore.
      $taskFixedTarget=docker exec -i $taskDatabase psql -U postgres -d household_restore -Atc "SELECT title FROM recipes.recipes WHERE id='$taskRecipe'"
      if($LASTEXITCODE -ne 0 -or $taskFixedTarget -ne 'After restore'){throw 'Automatic restore-check wrote into the fixed household_restore target'}
      $taskAutoLeftovers=docker exec -i $taskDatabase psql -U postgres -d household_restore -Atc "SELECT count(*) FROM pg_database WHERE datname LIKE 'household\_restore\_auto\_%'"
      if($LASTEXITCODE -ne 0 -or $taskAutoLeftovers -ne '0'){throw 'Automatic restore-check left its temporary database behind'}
      $taskRestoreTimer.Stop()
      $taskRehearsalTimer.Stop()
      # Published only after every run-owned resource is removed.
      $taskReport=[ordered]@{passed=$true;run=$taskRun;image=$BackupImage;automaticRestoreCheck='per-run database restored, verified and dropped';source='disposable household_fixture';target='disposable household_restore';snapshot=$taskSnapshot;domainValue=$taskRestored;stockProjection=$taskStock;pantryTarget=$taskTarget;pantryDaily=$taskPantryDaily;stockDuplicateInserted=$taskStockDuplicate;pantryBatch=$taskPantryBatch;pantryPrivateDraft=$taskPantryDraft;pantryBatchUniqueConstraint=$taskPantryBatchDuplicate;durableCompletion=$taskCheckout;recipeVersionsAfterEdit=$taskRecipeAfter;cookingTimers=$taskCookingBefore;cookingRecord=$taskCookingResult;cookingDuplicateInserted=$taskCookingDuplicate;cookingStockPosting=$taskCookingPostingResult;cookingStockDuplicateInserted=$taskCookingPostingDuplicate;planningComponents=$taskPlanning;planningDuplicateInserted=$taskPlanningDuplicate;planningParticipants=$taskParticipants;planningParticipantIdentities=$taskParticipantIdentities;mealReservation=$taskReservationResult;planningIngredientBinding=$taskPlanningBindingResult;planningPurchaseScope=$taskPurchaseResult;planningPurchaseProof=$taskPurchaseProof;planningPurchaseDetailValidation=$taskPurchaseDetailValidation;planningPurchaseDuplicateInserted=$taskPurchaseDuplicate;expensePosted=$taskExpenseResult;expenseMinimalProof=$taskExpenseProof;expenseDuplicateInserted=$taskExpenseDuplicate;expenseLogicalSnapshotEqual=($taskExpenseBefore -ceq $taskExpenseAfter);financialBindings=$taskFinancialBindings;financialRequirements=$taskFinancialRequirements;hashedFiles=2;includesOriginalAndPreview=$true;backupSeconds=[Math]::Round($taskBackupTimer.Elapsed.TotalSeconds,2);restoreAndVerifySeconds=[Math]::Round($taskRestoreTimer.Elapsed.TotalSeconds,2);rehearsalSeconds=[Math]::Round($taskRehearsalTimer.Elapsed.TotalSeconds,2);scope='Small synthetic local fixture; not acceptance of a production RTO/RPO or authenticated restored-service replay';verifiedAt=[DateTime]::UtcNow.ToString('o')} | ConvertTo-Json
    } finally {
      foreach($taskVolume in @($taskRepoVolume,$taskWorkVolume)){
        try{docker volume rm $taskVolume 2>&1 | Out-Null;if($LASTEXITCODE -ne 0){$taskCleanupErrors.Add("volume $taskVolume")}}catch{$taskCleanupErrors.Add("volume $taskVolume")}
      }
    }
  } catch {
    $taskFailure=$_
    throw
  } finally {
    # Remove only what this run created: its container, its directory and fixture uploads.
    if($taskContainer){
      try{docker rm -f $taskContainer 2>&1 | Out-Null;if($LASTEXITCODE -ne 0){$taskCleanupErrors.Add("container $taskDatabase")}}catch{$taskCleanupErrors.Add("container $taskDatabase")}
    }
    if($taskDirectory -and (Test-Path -LiteralPath $taskDirectory)){
      try{Remove-Item -LiteralPath $taskDirectory -Recurse -Force}catch{$taskCleanupErrors.Add("directory $taskDirectory")}
    }
    if($taskCleanupErrors.Count){
      $taskCleanupMessage='Recovery rehearsal could not remove: '+($taskCleanupErrors -join ', ')
      # Keep a rehearsal failure as the reported error; otherwise cleanup alone fails the run.
      if($taskFailure){Write-Warning $taskCleanupMessage}else{throw "$taskCleanupMessage; the rehearsal is not reported as passed"}
    }
  }
} finally {
  Pop-Location
}
if($taskReport){
  # A run-specific report: an earlier pass can never stand in for this run.
  $taskReportPath=Join-Path $taskRoot "outputs/recovery-review/report-$taskRun.json"
  $taskReport | Set-Content $taskReportPath
  Get-Content $taskReportPath
}
